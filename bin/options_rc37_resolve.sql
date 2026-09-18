-- rc.37 options 冲突的可选手动处理，仅用于 MySQL 5.7.8+ / RDS MySQL。
-- 正常同名重复无需执行：已确认由官方启动迁移自动去重，保留最后读取的一条。
-- 以下仅用于明确指定保留值，或统一大小写/尾随空格造成的重名。
-- 不删除配置行、不创建/删除索引，不自动修改其它 key。
-- WARNING: 先完成 options_rc37_backup.sql；处理至迁移结束期间暂停后台配置修改。
-- 按节执行；NULL 是保护默认值，未填写时不会更新配置。
-- 第一、二节使用同一 SQL 会话；更换连接后必须重新设置 key 和摘要变量。

-- 第一节：把 NULL 换成要保留的准确配置名，再执行查询。
-- 应使用程序识别的键名，例如 ModelPrice、billing_setting.billing_expr。
-- 查询按原表排序规则匹配，便于一起看到大小写/尾随空格的变体。
SET @rc37_option_key = NULL;

-- 本节会显示选中的配置值，仅在数据库控制台核对，不要公开包含密钥的结果。
SELECT
    `key` AS stored_key,
    HEX(`key`) AS key_bytes,
    SHA2(CAST(`value` AS BINARY), 256) AS value_sha256,
    `value` AS option_value
FROM `options`
WHERE `key` = @rc37_option_key;

-- 第二节：将下面的 NULL 换成第一节中决定保留的 value_sha256。
-- 不根据返回顺序猜测哪个值是最新的；NULL 值不能作为保留配置。
SET @rc37_keep_value_sha256 = NULL;
SET @rc37_backup_rows = NULL;
SET @rc37_chosen_value = NULL;

-- 备份不存在时本句报错；变量保持 NULL，即使工具继续执行，UPDATE 也不生效。
SELECT COUNT(*) INTO @rc37_backup_rows
FROM `options_backup_rc37_20260918`;

START TRANSACTION;

-- 锁定选中的现有配置值，避免该值在事务内被其它操作改写。
-- 无匹配时 chosen_value 保持 NULL，后续更新不会执行。
SELECT `value` INTO @rc37_chosen_value
FROM `options`
WHERE `key` = @rc37_option_key
  AND SHA2(CAST(`value` AS BINARY), 256) = @rc37_keep_value_sha256
LIMIT 1
FOR UPDATE;

-- 将这一组重名行统一成相同键名和选定值，启动时保留哪一行就不再影响结果。
-- 重复执行只会设置相同值；不删除任何原始行，原值也已保存在独立备份表。
UPDATE `options`
SET `key` = @rc37_option_key,
    `value` = @rc37_chosen_value
WHERE `key` = @rc37_option_key
  AND @rc37_option_key IS NOT NULL
  AND OCTET_LENGTH(TRIM(@rc37_option_key)) > 0
  AND @rc37_chosen_value IS NOT NULL
  AND @rc37_backup_rows > 0;

SELECT
    ROW_COUNT() AS updated_rows,
    CASE
        WHEN @rc37_option_key IS NULL OR OCTET_LENGTH(TRIM(@rc37_option_key)) = 0
            THEN 'SKIPPED_KEY_REQUIRED'
        WHEN @rc37_backup_rows IS NULL OR @rc37_backup_rows = 0
            THEN 'SKIPPED_BACKUP_REQUIRED'
        WHEN @rc37_chosen_value IS NULL
            THEN 'SKIPPED_VALUE_NOT_FOUND'
        ELSE 'NORMALIZED'
    END AS resolution_status;

COMMIT;

-- 第三节：重跑 options_rc37_preflight.sql。
-- 本次处理的 key 应变为 key_spelling_variants=1、value_variants=1；
-- row_count 仍可能大于 1，这些相同的重复行由发布时的官方迁移自动清理。
-- 有单列唯一键的表不会自动重建；原表没有重复项时无需使用本文件。
