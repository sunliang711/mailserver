package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/sunliang711/mailserver/internal/config"
	"github.com/sunliang711/mailserver/internal/db"
)

func TestCronScheduleTimezone(t *testing.T) {
	after := time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		expr string
		tz   string
		want time.Time
	}{
		{"utc", "0 2 * * *", "UTC", time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)},
		{"singapore", "0 2 * * *", "Asia/Singapore", time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)},
		{"daily descriptor", "@daily", "Asia/Singapore", time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)},
		{"weekly", "0 2 * * 1", "Asia/Singapore", time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)},
		{"interval", "@every 1h", "Asia/Singapore", after.Add(time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := config.CronLocation(tc.tz)
			if err != nil {
				t.Fatal(err)
			}
			sched, err := parseSchedule(tc.expr, loc)
			if err != nil {
				t.Fatal(err)
			}
			if got := sched.Next(after); !got.Equal(tc.want) {
				t.Fatalf("next run = %v, want %v", got, tc.want)
			}
			preview, err := PreviewCron(tc.expr, 5, loc)
			if err != nil || len(preview) != 5 {
				t.Fatalf("preview = %v, err = %v", preview, err)
			}
			for i, at := range preview {
				if at.Location() != time.UTC || (i > 0 && !at.After(preview[i-1])) {
					t.Fatalf("preview must contain increasing UTC timestamps: %v", preview)
				}
			}
		})
	}
	for _, expr := range []string{"", "invalid", "TZ=UTC 0 2 * * *", "CRON_TZ=Asia/Singapore @daily", "TZ=UTC"} {
		if err := ValidateCron(expr); err == nil {
			t.Errorf("expression %q must be rejected", expr)
		}
	}
}

func TestEngineReloadTimezone(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "scheduler.db"), dir, config.DefaultSystemSettings(3000, false))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// 固定为每日任务，避免测试期间触发真实的清理或 SMTP 检查。
	if _, err := store.DB().ExecContext(ctx, `UPDATE cron_jobs SET cron_expr = '0 2 * * *'`); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(store, nil, nil, zerolog.Nop(), nil, nil)
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	defer engine.Stop()

	for _, tz := range []string{"UTC", "Asia/Singapore", "America/New_York", "Asia/Kathmandu", "UTC"} {
		settings, err := store.GetSystemSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		settings.CronTimezone = tz
		if err := store.UpdateSystemSettings(ctx, settings, "test"); err != nil {
			t.Fatal(err)
		}
		if err := engine.ReloadAll(ctx); err != nil {
			t.Fatal(err)
		}
		loc, err := config.CronLocation(tz)
		if err != nil {
			t.Fatal(err)
		}
		jobs, err := store.ListCronJobs(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, job := range jobs {
			if !job.Enabled {
				if job.NextRunAt != nil {
					t.Fatal("disabled jobs must not have a next run")
				}
				continue
			}
			entry := engine.c.Entry(engine.entryIDs[job.ID])
			if job.NextRunAt == nil || !job.NextRunAt.Equal(entry.Next) || entry.Next.In(loc).Hour() != 2 || entry.Next.In(loc).Minute() != 0 {
				t.Fatalf("timezone %s: persisted next run %v does not match scheduled run %v", tz, job.NextRunAt, entry.Next)
			}
		}
		if got := len(engine.c.Entries()); got != 3 {
			t.Fatalf("reload must replace existing entries, got %d entries", got)
		}
	}
}

func TestCronScheduleDSTAndFractionalOffsets(t *testing.T) {
	for _, tc := range []struct {
		name  string
		tz    string
		expr  string
		after string
		want  string
	}{
		{"spring gap", "America/New_York", "30 2 * * *", "2026-03-08T06:00:00Z", "2026-03-09T06:30:00Z"},
		{"autumn repeated hour", "America/New_York", "30 1 * * *", "2026-11-01T05:45:00Z", "2026-11-01T06:30:00Z"},
		{"quarter hour offset", "Asia/Kathmandu", "0 2 * * *", "2026-12-04T01:00:00Z", "2026-12-04T20:15:00Z"},
		{"half hour offset", "Australia/Darwin", "0 2 * * *", "2026-12-04T01:00:00Z", "2026-12-04T16:30:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := config.CronLocation(tc.tz)
			if err != nil {
				t.Fatal(err)
			}
			schedule, err := parseSchedule(tc.expr, loc)
			if err != nil {
				t.Fatal(err)
			}
			after, err := time.Parse(time.RFC3339, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			want, err := time.Parse(time.RFC3339, tc.want)
			if err != nil {
				t.Fatal(err)
			}
			if got := schedule.Next(after); !got.Equal(want) {
				t.Fatalf("next run = %v, want %v", got, want)
			}
		})
	}
}
