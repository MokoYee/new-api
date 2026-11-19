-- rc51 升级辅助脚本，适用于 MySQL 5.7.8+。
--
-- 执行方式：
--   1. 上线前保持 @rc51_phase = 'PRE_RELEASE' 执行一次。
--   2. 确认结果后发布 rc51，等待 rc51 首次启动并完成 AutoMigrate。
--   3. 将 @rc51_phase 改为 'POST_RELEASE'，在同一主库执行一次。
--
-- 本脚本不会启动服务、连接 Redis、修改用户额度或修改 Ark 预扣费逻辑。
-- 直接执行 SQL 前先确认当前连接的是应用主库，而不是日志库。

SET @rc51_phase = 'PRE_RELEASE';
SET @rc51_pat_cutoff = UNIX_TIMESTAMP('2026-11-19 00:00:00');

SELECT
    @rc51_phase AS phase,
    DATABASE() AS current_database,
    VERSION() AS mysql_version,
    @@collation_database AS database_collation;

-- 1. options 预检查，只读。
SHOW CREATE TABLE `options`;
SHOW INDEX FROM `options`;

SELECT
    COUNT(*) AS total_rows,
    COALESCE(SUM(`key` IS NULL), 0) AS null_key_rows,
    COALESCE(SUM(`key` IS NOT NULL AND OCTET_LENGTH(`key`) = 0), 0) AS empty_key_rows,
    COALESCE(SUM(`key` IS NOT NULL AND OCTET_LENGTH(TRIM(`key`)) = 0), 0) AS whitespace_key_rows,
    COALESCE(SUM(`value` IS NULL), 0) AS null_value_rows
FROM `options`;

SELECT
    MIN(`key`) AS option_key,
    COUNT(*) AS row_count,
    COUNT(DISTINCT SHA2(CAST(`key` AS BINARY), 256)) AS key_spelling_variants,
    COUNT(DISTINCT SHA2(CAST(`value` AS BINARY), 256))
        + IF(SUM(`value` IS NULL) > 0, 1, 0) AS value_variants
FROM `options`
WHERE `key` IS NOT NULL
  AND OCTET_LENGTH(`key`) > 0
GROUP BY `key`
HAVING COUNT(*) > 1
ORDER BY option_key;

-- 2. 备份旧版 users.access_token。
-- 旧令牌没有 scope 字段，rc51 在退休时间前会保留其原有访问行为。
CREATE TABLE IF NOT EXISTS `legacy_access_tokens_backup_rc51_20261119` AS
SELECT
    id AS user_id,
    access_token,
    access_token_created_at,
    UNIX_TIMESTAMP() AS backed_up_at
FROM `users`
WHERE access_token IS NOT NULL
  AND access_token <> '';

SELECT
    (SELECT COUNT(*) FROM `users` WHERE access_token IS NOT NULL AND access_token <> '') AS source_legacy_tokens,
    (SELECT COUNT(*) FROM `legacy_access_tokens_backup_rc51_20261119`) AS backup_legacy_tokens;

-- 3. 发布前保护旧令牌退休时间。
-- rc51 启动时使用 INSERT ... ON CONFLICT/ON DUPLICATE KEY，不会覆盖已有值。
-- 9223372036854775807 对当前 Unix 时间比较等同于永不过期。
START TRANSACTION;

UPDATE `options`
SET `value` = '9223372036854775807'
WHERE `key` = 'LegacyAccessTokenRetireAt'
  AND @rc51_phase = 'PRE_RELEASE';

INSERT INTO `options` (`key`, `value`)
SELECT 'LegacyAccessTokenRetireAt', '9223372036854775807'
WHERE @rc51_phase = 'PRE_RELEASE'
  AND NOT EXISTS (
      SELECT 1 FROM `options` WHERE `key` = 'LegacyAccessTokenRetireAt'
  );

SELECT `key`, `value`
FROM `options`
WHERE `key` = 'LegacyAccessTokenRetireAt';

COMMIT;

-- 4. 检查额度字段。rc51 会在启动前拒绝 32 位额度字段。
-- 这里只输出结果，不自动 ALTER，避免误改变线上字段属性。
SELECT
    c.TABLE_NAME,
    c.COLUMN_NAME,
    c.COLUMN_TYPE,
    c.IS_NULLABLE,
    c.COLUMN_DEFAULT
FROM information_schema.COLUMNS c
WHERE c.TABLE_SCHEMA = DATABASE()
  AND c.TABLE_NAME = 'users'
  AND c.COLUMN_NAME IN ('quota', 'used_quota', 'aff_quota', 'aff_history')
ORDER BY FIELD(c.COLUMN_NAME, 'quota', 'used_quota', 'aff_quota', 'aff_history');

-- 5. 发布后 PAT 迁移。
-- user_access_tokens 由 rc51 AutoMigrate 创建，因此 PRE_RELEASE 阶段自动跳过。
-- 当前截止时间应替换为实际发布前的时间点。
SET @rc51_all_scopes = JSON_ARRAY(
    'account_security:read',
    'account_security:write',
    'api_key:read',
    'api_key:reveal',
    'api_key:write',
    'audit:read',
    'billing:read',
    'billing:write',
    'channel:operate',
    'channel:read',
    'channel:secret_view',
    'channel:sensitive_write',
    'channel:write',
    'deployment:read',
    'deployment:write',
    'group:read',
    'group:write',
    'log:read',
    'model:read',
    'model:write',
    'ops:read',
    'ops:write',
    'option:read',
    'option:write',
    'plugin:read',
    'plugin:write',
    'profile:read',
    'profile:write',
    'redemption:read',
    'redemption:write',
    'task_plugin:bind',
    'usage:read',
    'user:read',
    'user:write',
    'wallet:read',
    'wallet:write'
);

SET @rc51_pat_table_exists = (
    SELECT COUNT(*)
    FROM information_schema.TABLES
    WHERE TABLE_SCHEMA = DATABASE()
      AND TABLE_NAME = 'user_access_tokens'
);

SET @rc51_pat_preview_sql = IF(
    @rc51_phase = 'POST_RELEASE' AND @rc51_pat_table_exists = 1,
    'SELECT COUNT(*) AS pat_rows_to_update FROM user_access_tokens WHERE created_at < @rc51_pat_cutoff AND expires_at > 0',
    'SELECT 0 AS pat_rows_to_update, ''skipped_before_rc51_automigrate'' AS status'
);
PREPARE rc51_pat_preview FROM @rc51_pat_preview_sql;
EXECUTE rc51_pat_preview;
DEALLOCATE PREPARE rc51_pat_preview;

SET @rc51_pat_update_sql = IF(
    @rc51_phase = 'POST_RELEASE' AND @rc51_pat_table_exists = 1,
    'UPDATE user_access_tokens SET scopes = @rc51_all_scopes, expires_at = 0 WHERE created_at < @rc51_pat_cutoff AND expires_at > 0',
    'SELECT ''skipped_before_rc51_automigrate'' AS status'
);
PREPARE rc51_pat_update FROM @rc51_pat_update_sql;
EXECUTE rc51_pat_update;
DEALLOCATE PREPARE rc51_pat_update;

SELECT
    @rc51_phase AS phase,
    @rc51_pat_table_exists AS pat_table_exists,
    CASE
        WHEN @rc51_phase = 'PRE_RELEASE' THEN 'pre-release checks and legacy token protection completed'
        WHEN @rc51_phase = 'POST_RELEASE' AND @rc51_pat_table_exists = 1 THEN 'PAT migration completed'
        ELSE 'post-release PAT migration skipped because rc51 table is unavailable'
    END AS result;
