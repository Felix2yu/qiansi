-- 014：联系打卡（历史迁移，保留原样）
--
-- 跟进节奏功能已移除，这张表不再被任何业务逻辑读取；021 迁移已清空全部记录。
-- 保留空表和主键约束只是为了让旧库升级、备份恢复和联系人合并仍能安全走完流程。
-- 主键仍为 (person_id, day)，同一天的数据天然幂等。
CREATE TABLE IF NOT EXISTS contact_checkins (
    person_id TEXT NOT NULL,
    day TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (person_id, day),
    FOREIGN KEY (person_id) REFERENCES people(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_contact_checkins_person ON contact_checkins(person_id);
