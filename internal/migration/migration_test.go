package migration

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/sunliang711/mailserver/internal/config"
	"github.com/sunliang711/mailserver/internal/crypto"
	"github.com/sunliang711/mailserver/internal/db"
)

func TestExportInspectImportAcrossInstances(t *testing.T) {
	ctx := context.Background()

	// Instance A
	dirA := t.TempDir()
	keyA, _ := config.EnsureMasterKey(dirA, "")
	cipherA, _ := crypto.NewCipher(keyA)
	storeA, err := db.Open(filepath.Join(dirA, "a.db"), dirA, config.DefaultSystemSettings(3000, false))
	if err != nil {
		t.Fatal(err)
	}
	defer storeA.Close()

	if err := storeA.SaveSMTPConfig(ctx, cipherA, db.SMTPConfig{
		Host:     "smtp.example.com",
		Port:     465,
		User:     "noreply@example.com",
		Password: "smtp-secret-password",
	}, "admin"); err != nil {
		t.Fatal(err)
	}

	plainKey, prefix, hash, _ := crypto.GenerateAPIKey()
	encKey, _ := cipherA.EncryptString(plainKey)
	if err := storeA.CreateClient(ctx, &db.Client{
		ID:           crypto.NewULID(),
		Name:         "billing-service",
		KeyPrefix:    prefix,
		KeyHash:      hash,
		KeyEncrypted: encKey,
		Enabled:      true,
		RateLimitRPM: 60,
	}); err != nil {
		t.Fatal(err)
	}

	if err := storeA.InsertMailLog(ctx, &db.MailLog{
		ID:         crypto.NewULID(),
		ClientName: "billing-service",
		Source:     "api",
		Recipient:  "user@example.com",
		Subject:    "Invoice",
		Status:     "succeeded",
		DurationMs: 42,
		CreatedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	adminHashA, err := crypto.HashPassword("old-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	if err := storeA.CreateAdmin(ctx, &db.Admin{
		ID:           crypto.NewULID(),
		Username:     "admin",
		PasswordHash: adminHashA,
		IsActive:     true,
	}); err != nil {
		t.Fatal(err)
	}

	svcA := NewService(storeA, cipherA)
	bundle, err := svcA.Export(ctx, ExportOptions{
		IncludeMailLogs:  true,
		IncludeAdmins:    true,
		IncludeAuditLogs: true,
		Passphrase:       "migrate-pass-2026",
	})
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}

	// Instance B with distinct master key and existing admin "eagle"
	dirB := t.TempDir()
	keyB, _ := config.EnsureMasterKey(dirB, "")
	cipherB, _ := crypto.NewCipher(keyB)
	storeB, err := db.Open(filepath.Join(dirB, "b.db"), dirB, config.DefaultSystemSettings(3000, false))
	if err != nil {
		t.Fatal(err)
	}
	defer storeB.Close()

	eagleHashB, err := crypto.HashPassword("new-pass-456")
	if err != nil {
		t.Fatal(err)
	}
	if err := storeB.CreateAdmin(ctx, &db.Admin{
		ID:           crypto.NewULID(),
		Username:     "eagle",
		PasswordHash: eagleHashB,
		IsActive:     true,
	}); err != nil {
		t.Fatal(err)
	}

	svcB := NewService(storeB, cipherB)
	summary, err := svcB.Inspect(ctx, bundle, "migrate-pass-2026")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if summary.Counts.Clients != 1 || summary.Counts.MailLogs != 1 || summary.Counts.Admins != 1 {
		t.Fatalf("unexpected summary counts: %+v", summary.Counts)
	}

	counts, err := svcB.Import(ctx, bundle, ImportOptions{
		Passphrase:       "migrate-pass-2026",
		Mode:             "merge",
		ConflictStrategy: "skip",
		IncludeMailLogs:  true,
		IncludeAdmins:    true,
		IncludeAuditLogs: true,
	})
	if err != nil {
		t.Fatalf("Import failed: %v", err)
	}
	if counts.Clients != 1 || counts.MailLogs != 1 || counts.Admins != 1 {
		t.Fatalf("unexpected import counts: %+v", counts)
	}

	importedAdmin, err := storeB.GetAdminByUsername(ctx, "admin")
	if err != nil || !crypto.VerifyPassword(importedAdmin.PasswordHash, "old-pass-123") {
		t.Fatalf("expected imported admin 'admin' with working password, got %+v, err=%v", importedAdmin, err)
	}
	if _, err := storeB.GetAdminByUsername(ctx, "eagle"); err != nil {
		t.Fatalf("expected existing admin 'eagle' to remain, err=%v", err)
	}

	smtpB, err := storeB.GetSMTPConfig(ctx, cipherB)
	if err != nil || smtpB.Password != "smtp-secret-password" {
		t.Fatalf("re-encrypted SMTP password mismatch: %q, err=%v", smtpB.Password, err)
	}

	clB, err := storeB.GetClientByKeyHash(ctx, crypto.HashAPIKey(plainKey))
	if err != nil || clB.Name != "billing-service" {
		t.Fatalf("imported client lookup failed: %+v, err=%v", clB, err)
	}
	decKeyB, err := cipherB.DecryptString(clB.KeyEncrypted)
	if err != nil || decKeyB != plainKey {
		t.Fatalf("re-encrypted client key mismatch: %q, err=%v", decKeyB, err)
	}
}

func TestSafeKeepConfigMigration(t *testing.T) {
	ctx := context.Background()

	newInst := func(name string) (*db.Store, *crypto.Cipher, *Service) {
		t.Helper()
		dir := t.TempDir()
		key, err := config.EnsureMasterKey(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		cipher, err := crypto.NewCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		store, err := db.Open(filepath.Join(dir, name+".db"), dir, config.DefaultSystemSettings(3000, false))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		return store, cipher, NewService(store, cipher)
	}

	findMigrationBackup := func(t *testing.T, store *db.Store) db.CronJob {
		t.Helper()
		jobs, err := store.ListCronJobs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range jobs {
			if j.JobKey == "migration_backup" {
				return j
			}
		}
		t.Fatal("migration_backup job not found")
		return db.CronJob{}
	}

	buildSafeKeepConfig := func(t *testing.T, cipher *crypto.Cipher, baseURL, apiKey, targets, path, mode, rename, passphrase string) string {
		t.Helper()
		apiKeyEnc := ""
		if apiKey != "" {
			var err error
			apiKeyEnc, err = cipher.EncryptString(apiKey)
			if err != nil {
				t.Fatal(err)
			}
		}
		passEnc := ""
		if passphrase != "" {
			var err error
			passEnc, err = cipher.EncryptString(passphrase)
			if err != nil {
				t.Fatal(err)
			}
		}
		b, err := json.Marshal(map[string]any{
			"api_base_url":         baseURL,
			"api_key_encrypted":    apiKeyEnc,
			"targets":              targets,
			"path":                 path,
			"mode":                 mode,
			"rename":               rename,
			"passphrase_encrypted": passEnc,
			"include_admins":       true,
			"include_mail_logs":    true,
			"include_audit_logs":   false,
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	storeA, cipherA, svcA := newInst("a")
	mbA := findMigrationBackup(t, storeA)
	cfgA := buildSafeKeepConfig(t, cipherA, "https://safekeep.a.local", "sk_source_secret", "s3-prod,oss-dr", "mail/prod", "async", "latest.msbundle", "bundle-pass-123")
	if err := storeA.UpdateCronJob(ctx, mbA.ID, "15 3 * * *", true, 420, cfgA); err != nil {
		t.Fatal(err)
	}

	bundle, err := svcA.Export(ctx, ExportOptions{Passphrase: "export-pass-1"})
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}

	// 1. Fresh instance B imports with default merge + skip -> SafeKeep config MUST be imported and re-encrypted.
	storeB, cipherB, svcB := newInst("b")
	sumB, err := svcB.Inspect(ctx, bundle, "export-pass-1")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if !sumB.Includes.SafeKeep || sumB.SafeKeep == nil || !sumB.SafeKeep.Configured || sumB.SafeKeep.Conflict {
		t.Fatalf("unexpected SafeKeep summary on fresh target: includes=%+v safekeep=%+v", sumB.Includes, sumB.SafeKeep)
	}
	if sumB.SafeKeep.APIBaseURL != "https://safekeep.a.local" || !sumB.SafeKeep.HasAPIKey || !sumB.SafeKeep.HasPassphrase || sumB.SafeKeep.Targets != "s3-prod,oss-dr" {
		t.Fatalf("unexpected SafeKeep inspect fields: %+v", sumB.SafeKeep)
	}

	countsB, err := svcB.Import(ctx, bundle, ImportOptions{
		Passphrase:       "export-pass-1",
		Mode:             "merge",
		ConflictStrategy: "skip",
	})
	if err != nil {
		t.Fatalf("Import failed: %v", err)
	}
	if countsB.CronJobs != 1 {
		t.Fatalf("expected 1 cron job (migration_backup) imported on fresh target, got %d", countsB.CronJobs)
	}

	mbB := findMigrationBackup(t, storeB)
	if !mbB.Enabled || mbB.CronExpr != "15 3 * * *" || mbB.TimeoutSec != 420 {
		t.Fatalf("unexpected imported migration_backup metadata: %+v", mbB)
	}
	parsedB := parseSafeKeepConfig(mbB.ConfigJSON)
	if parsedB.APIBaseURL != "https://safekeep.a.local" || parsedB.Targets != "s3-prod,oss-dr" || parsedB.Path != "mail/prod" || parsedB.Mode != "async" || parsedB.Rename != "latest.msbundle" {
		t.Fatalf("unexpected imported SafeKeep config: %+v", parsedB)
	}
	if parsedB.APIKey != "" || parsedB.Passphrase != "" {
		t.Fatal("plaintext SafeKeep secrets must not be stored in target DB")
	}
	decAPIKeyB, err := cipherB.DecryptString(parsedB.APIKeyEncrypted)
	if err != nil || decAPIKeyB != "sk_source_secret" {
		t.Fatalf("re-encrypted SafeKeep api_key mismatch: %q, err=%v", decAPIKeyB, err)
	}
	decPassB, err := cipherB.DecryptString(parsedB.PassphraseEncrypted)
	if err != nil || decPassB != "bundle-pass-123" {
		t.Fatalf("re-encrypted SafeKeep passphrase mismatch: %q, err=%v", decPassB, err)
	}

	// 2. Target C already has SafeKeep configured -> Inspect reports conflict; skip keeps C, overwrite replaces with A.
	storeC, cipherC, svcC := newInst("c")
	mbC := findMigrationBackup(t, storeC)
	cfgC := buildSafeKeepConfig(t, cipherC, "https://safekeep.c.local", "sk_target_existing", "local-nas", "mail/c", "sync", "", "")
	if err := storeC.UpdateCronJob(ctx, mbC.ID, "0 5 * * *", true, 300, cfgC); err != nil {
		t.Fatal(err)
	}

	sumC, err := svcC.Inspect(ctx, bundle, "export-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	if sumC.SafeKeep == nil || !sumC.SafeKeep.Conflict {
		t.Fatalf("expected SafeKeep conflict when target already configured, got %+v", sumC.SafeKeep)
	}

	if _, err := svcC.Import(ctx, bundle, ImportOptions{
		Passphrase:       "export-pass-1",
		Mode:             "merge",
		ConflictStrategy: "skip",
	}); err != nil {
		t.Fatal(err)
	}
	mbCAfterSkip := findMigrationBackup(t, storeC)
	if parseSafeKeepConfig(mbCAfterSkip.ConfigJSON).APIBaseURL != "https://safekeep.c.local" {
		t.Fatal("merge+skip must preserve existing SafeKeep config on target")
	}

	// Opting out of SafeKeep on import must preserve C even in overwrite/replace mode.
	includeFalse := false
	if _, err := svcC.Import(ctx, bundle, ImportOptions{
		Passphrase:       "export-pass-1",
		Mode:             "merge",
		ConflictStrategy: "overwrite",
		IncludeSafeKeep:  &includeFalse,
	}); err != nil {
		t.Fatal(err)
	}
	if parseSafeKeepConfig(findMigrationBackup(t, storeC).ConfigJSON).APIBaseURL != "https://safekeep.c.local" {
		t.Fatal("include_safekeep=false must preserve target SafeKeep config even with overwrite")
	}

	// Overwrite with SafeKeep included replaces C's SafeKeep config with A's.
	if _, err := svcC.Import(ctx, bundle, ImportOptions{
		Passphrase:       "export-pass-1",
		Mode:             "merge",
		ConflictStrategy: "overwrite",
	}); err != nil {
		t.Fatal(err)
	}
	mbCAfterOverwrite := findMigrationBackup(t, storeC)
	parsedC := parseSafeKeepConfig(mbCAfterOverwrite.ConfigJSON)
	if parsedC.APIBaseURL != "https://safekeep.a.local" {
		t.Fatalf("expected overwritten SafeKeep URL, got %q", parsedC.APIBaseURL)
	}
	if decKeyC, err := cipherC.DecryptString(parsedC.APIKeyEncrypted); err != nil || decKeyC != "sk_source_secret" {
		t.Fatalf("expected re-encrypted SafeKeep key after overwrite, got %q, err=%v", decKeyC, err)
	}

	// 3. Export with IncludeSafeKeep=false omits migration_backup from bundle.
	noSKBundle, err := svcA.Export(ctx, ExportOptions{IncludeSafeKeep: &includeFalse})
	if err != nil {
		t.Fatal(err)
	}
	noSKSum, err := svcB.Inspect(ctx, noSKBundle, "")
	if err != nil {
		t.Fatal(err)
	}
	if noSKSum.Includes.SafeKeep || noSKSum.SafeKeep == nil || noSKSum.SafeKeep.Configured {
		t.Fatalf("expected SafeKeep excluded when IncludeSafeKeep=false, got includes=%+v safekeep=%+v", noSKSum.Includes, noSKSum.SafeKeep)
	}
}
