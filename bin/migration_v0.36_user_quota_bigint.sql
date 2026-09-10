-- rc.36 生产前置迁移：将 users 钱包与邀请额度列扩容为 BIGINT。
--
-- 使用说明：
-- 1. 本脚本只针对 MySQL / InnoDB，必须由运维在发布应用前手动执行。
-- 2. ALTER TABLE 可能重建 users 表，请在业务低峰执行并提前确认 RDS 的
--    metadata lock、磁盘空间和变更窗口。
-- 3. 脚本不修改额度数据、不删除字段、不处理其他表。

SELECT
    TABLE_NAME,
    COLUMN_NAME,
    COLUMN_TYPE,
    IS_NULLABLE,
    COLUMN_DEFAULT
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = DATABASE()
  AND TABLE_NAME = 'users'
  AND COLUMN_NAME IN ('quota', 'used_quota', 'aff_quota', 'aff_history')
ORDER BY ORDINAL_POSITION;

ALTER TABLE `users`
    MODIFY COLUMN `quota` BIGINT NOT NULL DEFAULT 0,
    MODIFY COLUMN `used_quota` BIGINT NOT NULL DEFAULT 0,
    MODIFY COLUMN `aff_quota` BIGINT NOT NULL DEFAULT 0,
    MODIFY COLUMN `aff_history` BIGINT NOT NULL DEFAULT 0;

SELECT
    TABLE_NAME,
    COLUMN_NAME,
    COLUMN_TYPE,
    IS_NULLABLE,
    COLUMN_DEFAULT
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = DATABASE()
  AND TABLE_NAME = 'users'
  AND COLUMN_NAME IN ('quota', 'used_quota', 'aff_quota', 'aff_history')
ORDER BY ORDINAL_POSITION;
