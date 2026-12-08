-- 021：清空联系节奏遗留的历史打卡记录。
--
-- 跟进节奏功能已移除，contact_checkins 不再被任何业务逻辑读取。
-- 这里只删除数据、不删表：旧备份里仍有这张表，保留空表才能让那些备份正常恢复。
DELETE FROM contact_checkins;
