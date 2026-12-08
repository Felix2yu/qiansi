package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMigration021ClearsContactCheckins(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "clear_checkins.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer d.Close()

	applyThrough(t, d, 20)
	if _, err := d.ExecContext(ctx,
		"INSERT INTO people(id,name,created_at,updated_at) VALUES('p','甲','t','t')"); err != nil {
		t.Fatalf("seed person: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		"INSERT INTO contact_checkins(person_id,day,created_at) VALUES('p','2026-01-01','t')"); err != nil {
		t.Fatalf("seed checkin: %v", err)
	}

	if err := RunMigrations(ctx, d); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	if got := getVersion(ctx, d); got < 21 {
		t.Fatalf("schema_version = %d, want at least 21", got)
	}
	var count int
	if err := d.QueryRowContext(ctx, "SELECT COUNT(*) FROM contact_checkins").Scan(&count); err != nil {
		t.Fatalf("查询 contact_checkins: %v", err)
	}
	if count != 0 {
		t.Fatalf("历史打卡记录 = %d, want 0", count)
	}
	// 空表必须留着，否则旧备份恢复时会因为「不认识的表」被拒。
	if _, err := d.ExecContext(ctx, "SELECT 1 FROM contact_checkins LIMIT 1"); err != nil {
		t.Fatalf("contact_checkins 表不应被删除: %v", err)
	}

	// 迁移幂等：重复运行不能报错，也不能重新插入版本。
	if err := RunMigrations(ctx, d); err != nil {
		t.Fatalf("second RunMigrations: %v", err)
	}
	if err := d.QueryRowContext(ctx, "SELECT COUNT(*) FROM contact_checkins").Scan(&count); err != nil {
		t.Fatalf("二次查询 contact_checkins: %v", err)
	}
	if count != 0 {
		t.Fatalf("二次迁移后历史打卡记录 = %d, want 0", count)
	}
}
