-- ============================================================================
-- rc51 升级辅助脚本，适用于 MySQL 8.0.18。
-- ============================================================================
-- 【发布前执行】
-- 1. 保持 @rc51_phase = 'PRE_RELEASE'。
-- 2. 在计划发布前执行本脚本一次，确认备份数量、旧令牌保护结果和额度字段检查结果。
-- 3. 执行完成后再发布首次 rc51 镜像（当前修复发布使用 botapi-v1.0.0-rc51-v2）。
--
-- 【发布后执行】
-- 1. 等 rc51 应用启动完成 AutoMigrate，确认 user_access_tokens 表已经存在。
-- 2. 只把 @rc51_phase 改成 'POST_RELEASE'，其他配置保持不变。
-- 3. 在同一个应用主库再次执行本脚本，确认 PAT 更新数量和最终结果。
--
-- 当前假设发布时间为 20261119-143000（YYYYMMDD-HHMMSS，Asia/Shanghai，UTC+08:00）。
-- 只需要修改 @rc51_release_at，脚本会在 MySQL 内部转换为 PAT 的 created_at 比较值。
-- 不需要人工计算或填写 Unix 时间戳。
--
-- 本脚本不会启动服务、连接 Redis、修改用户额度或修改 Ark 预扣费逻辑。
-- 直接执行 SQL 前先确认当前连接的是应用主库，而不是日志库。

-- 【唯一需要切换的配置】
-- 发布前执行时使用 PRE_RELEASE。
-- 发布后执行时仅改为 POST_RELEASE。
SET @rc51_phase = 'PRE_RELEASE';
SET @rc51_release_at = '20261119-143000';
SET @rc51_release_at_dt = STR_TO_DATE(@rc51_release_at, '%Y%m%d-%H%i%s');
SET @rc51_pat_created_before = TIMESTAMPDIFF(
    SECOND,
    '1970-01-01 00:00:00',
    CONVERT_TZ(@rc51_release_at_dt, '+08:00', '+00:00')
);
SET @rc51_pat_table_exists = (
    SELECT COUNT(*)
    FROM information_schema.TABLES
    WHERE TABLE_SCHEMA = DATABASE()
      AND TABLE_NAME = 'user_access_tokens'
);

-- 使用支持 DELIMITER 的 MySQL 客户端执行本脚本。
-- 这个临时校验过程让阶段、时间和发布后表存在性校验真正中止脚本，
-- 避免只输出 ERROR 后仍继续修改令牌数据。
DELIMITER $$

DROP PROCEDURE IF EXISTS `rc51_validate_upgrade_input`$$
CREATE PROCEDURE `rc51_validate_upgrade_input`()
SQL SECURITY INVOKER
BEGIN
    IF @rc51_phase IS NULL OR @rc51_phase NOT IN ('PRE_RELEASE', 'POST_RELEASE') THEN
        SIGNAL SQLSTATE '45000'
            SET MESSAGE_TEXT = 'rc51_phase must be PRE_RELEASE or POST_RELEASE';
    END IF;

    IF @rc51_release_at IS NULL
       OR @rc51_release_at NOT REGEXP '^[0-9]{8}-[0-9]{6}$'
       OR @rc51_release_at_dt IS NULL
       OR DATE_FORMAT(@rc51_release_at_dt, '%Y%m%d-%H%i%s') <> @rc51_release_at
       OR @rc51_pat_created_before IS NULL
       OR @rc51_pat_created_before <= 0 THEN
        SIGNAL SQLSTATE '45000'
            SET MESSAGE_TEXT = 'rc51_release_at must be a valid YYYYMMDD-HHMMSS value';
    END IF;

    IF @rc51_phase = 'POST_RELEASE' AND @rc51_pat_table_exists = 0 THEN
        SIGNAL SQLSTATE '45000'
            SET MESSAGE_TEXT = 'user_access_tokens is missing after release; stop and check AutoMigrate';
    END IF;
END$$

CALL `rc51_validate_upgrade_input`()$$
DROP PROCEDURE `rc51_validate_upgrade_input`$$

DELIMITER ;

SELECT
    '请确认计划发布时间与 @rc51_release_at 一致，格式为 YYYYMMDD-HHMMSS' AS release_time_check,
    @rc51_release_at AS scheduled_release_at,
    DATE_FORMAT(@rc51_release_at_dt, '%Y-%m-%d %H:%i:%s') AS scheduled_release_at_readable,
    @rc51_phase AS selected_phase;

SELECT
    CASE
        WHEN @rc51_release_at REGEXP '^[0-9]{8}-[0-9]{6}$'
         AND @rc51_release_at_dt IS NOT NULL
         AND DATE_FORMAT(@rc51_release_at_dt, '%Y%m%d-%H%i%s') = @rc51_release_at
        THEN 'OK'
        ELSE 'ERROR: 发布时间必须是有效的 YYYYMMDD-HHMMSS，例如 20261119-143000'
    END AS release_time_format_check;

SELECT
    @rc51_phase AS phase,
    DATABASE() AS current_database,
    VERSION() AS mysql_version,
    @@collation_database AS database_collation;

-- ============================================================================
-- 【发布前执行区】PRE_RELEASE
-- 下面的备份、旧令牌保护和额度字段检查必须在发布前完成。
-- 发布后重复执行也不会重复覆盖旧令牌备份，但发布前必须确认结果。
-- ============================================================================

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

-- ============================================================================
-- 【发布后执行区】POST_RELEASE
-- 发布 rc51 并完成 AutoMigrate 后，改为 POST_RELEASE 再执行本区。
-- PRE_RELEASE 阶段会明确跳过 PAT 迁移，避免上线前误改 PAT 数据。
-- ============================================================================

-- user_access_tokens 由 rc51 AutoMigrate 创建，因此 PRE_RELEASE 阶段自动跳过。
-- 迁移计划发布时间前创建的全部 PAT，包括已经按 rc51 默认策略过期的旧 PAT。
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

SET @rc51_pat_preview_sql = IF(
    @rc51_phase = 'POST_RELEASE' AND @rc51_pat_table_exists = 1,
    'SELECT COUNT(*) AS pat_rows_to_update FROM user_access_tokens WHERE created_at < @rc51_pat_created_before',
    'SELECT 0 AS pat_rows_to_update, ''skipped_before_rc51_automigrate'' AS status'
);
PREPARE rc51_pat_preview FROM @rc51_pat_preview_sql;
EXECUTE rc51_pat_preview;
DEALLOCATE PREPARE rc51_pat_preview;

SET @rc51_pat_update_sql = IF(
    @rc51_phase = 'POST_RELEASE' AND @rc51_pat_table_exists = 1,
    'UPDATE user_access_tokens SET scopes = @rc51_all_scopes, expires_at = 0 WHERE created_at < @rc51_pat_created_before',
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
        ELSE 'unexpected phase state'
    END AS result;
