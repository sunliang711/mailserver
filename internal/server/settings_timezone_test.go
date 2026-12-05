package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/sunliang711/mailserver/internal/audit"
	"github.com/sunliang711/mailserver/internal/config"
	"github.com/sunliang711/mailserver/internal/crypto"
	"github.com/sunliang711/mailserver/internal/db"
	"github.com/sunliang711/mailserver/internal/email"
	"github.com/sunliang711/mailserver/internal/handler"
	"github.com/sunliang711/mailserver/internal/middleware"
	"github.com/sunliang711/mailserver/internal/migration"
	"github.com/sunliang711/mailserver/internal/scheduler"
	"github.com/sunliang711/mailserver/internal/service"
)

func TestSettingsCronTimezoneAPI(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Server: config.ServerConfig{DataDir: dir}, Defaults: config.DefaultSystemSettings(3000, false)}
	store, err := db.Open(filepath.Join(dir, "api.db"), dir, cfg.Defaults)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cipher, err := crypto.NewCipher(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	auditLog := audit.NewLogger(store)
	factory := email.NewFactory(store, cipher)
	mailSvc := service.NewMailService(zerolog.Nop(), factory, store, auditLog)
	migSvc := migration.NewService(store, cipher)
	sched := scheduler.NewEngine(store, factory, auditLog, zerolog.Nop(), cipher, migSvc)
	if err := sched.Start(); err != nil {
		t.Fatal(err)
	}
	defer sched.Stop()
	server := NewAdminServer(cfg, store, cipher, factory, mailSvc, sched, migSvc, auditLog, nil)
	engine := NewGinEngine(middleware.NewRequestLogger(zerolog.Nop()), server)
	RegisterRoutes(engine, handler.NewMailHandler(zerolog.Nop(), handler.NewStoreClientAuth(store), mailSvc, store, auditLog), server)
	token := ""
	request := func(method, path string, payload any, status int, out any) {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/admin/api/v1"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s status=%d, want %d: %s", method, path, res.Code, status, res.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var setup struct {
		Token string `json:"token"`
	}
	request(http.MethodPost, "/setup/init", map[string]string{"username": "admin", "password": "password123"}, http.StatusCreated, &setup)
	token = setup.Token
	var settings config.SystemSettings
	request(http.MethodGet, "/settings", nil, http.StatusOK, &settings)
	if settings.CronTimezone != "UTC" {
		t.Fatalf("default timezone = %q, want UTC", settings.CronTimezone)
	}
	for _, tz := range []string{"Asia/Singapore", "UTC", "Asia/Shanghai", "America/New_York", "Europe/London", "Asia/Kathmandu", "Factory", "Asia/Singapore"} {
		settings.CronTimezone = tz
		request(http.MethodPut, "/settings", settings, http.StatusOK, &settings)
		request(http.MethodGet, "/settings", nil, http.StatusOK, &settings)
		if settings.CronTimezone != tz {
			t.Fatalf("saved timezone = %q, want %q", settings.CronTimezone, tz)
		}
		loc, err := config.CronLocation(tz)
		if err != nil {
			t.Fatal(err)
		}
		var preview struct {
			NextRuns []time.Time `json:"next_runs"`
			Timezone string      `json:"timezone"`
		}
		request(http.MethodPost, "/cron-jobs/preview", map[string]string{"cron_expr": "0 2 * * *"}, http.StatusOK, &preview)
		if preview.Timezone != tz || len(preview.NextRuns) != 5 || preview.NextRuns[0].In(loc).Hour() != 2 {
			t.Fatalf("preview does not use saved timezone: %+v", preview)
		}
		var jobs struct {
			Items    []db.CronJob `json:"items"`
			Timezone string       `json:"timezone"`
		}
		request(http.MethodGet, "/cron-jobs", nil, http.StatusOK, &jobs)
		if jobs.Timezone != tz || len(jobs.Items) == 0 {
			t.Fatalf("job list timezone = %q, want %q", jobs.Timezone, tz)
		}
		for _, job := range jobs.Items {
			if job.JobKey == "cleanup_audit_logs" {
				if job.NextRunAt == nil || len(job.NextRuns) != 5 || !job.NextRunAt.Equal(job.NextRuns[0]) || job.NextRunAt.In(loc).Hour() != 2 {
					t.Fatalf("saving settings did not reschedule job: %+v", job)
				}
			}
		}
	}
	for _, tz := range []string{"Local", "Mars/Olympus", "invalid"} {
		settings.CronTimezone = tz
		request(http.MethodPut, "/settings", settings, http.StatusBadRequest, nil)
	}
	// 未传时区的旧客户端不能覆盖已保存的时区。
	request(http.MethodPut, "/settings", map[string]any{"send_timeout_sec": 30}, http.StatusOK, &settings)
	if settings.CronTimezone != "Asia/Singapore" {
		t.Fatal("legacy settings update overwrote the saved timezone")
	}
	for _, expr := range []string{"TZ=UTC 0 2 * * *", "CRON_TZ=Asia/Singapore @daily", "TZ=UTC"} {
		request(http.MethodPost, "/cron-jobs/preview", map[string]string{"cron_expr": expr}, http.StatusBadRequest, nil)
	}
	// 旧数据库缺少时区配置项时读取默认值。
	if _, err := store.DB().ExecContext(context.Background(), `DELETE FROM system_settings WHERE key = 'cron_timezone'`); err != nil {
		t.Fatal(err)
	}
	request(http.MethodGet, "/settings", nil, http.StatusOK, &settings)
	if settings.CronTimezone != "UTC" {
		t.Fatal("missing timezone setting must fall back to UTC")
	}
}
