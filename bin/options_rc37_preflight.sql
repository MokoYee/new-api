-- rc.37 发布前 options 预检查，仅用于 MySQL 5.7.8+ / RDS MySQL。
-- 在应用主库中执行，不要选 information_schema 或独立日志库。
-- 本文件仅查询，不修改表、不修改配置，也不输出配置值。
-- 备份见同目录 options_rc37_backup.sql，由运维单独执行。

-- 1. 确认当前连接的是应用主库。
SELECT
    DATABASE() AS current_database,
    VERSION() AS mysql_version,
    @@collation_database AS database_collation;

-- 2. 保存原表建表语句，并检查 key 列是否已有单列主键或唯一索引。
-- SHOW 只检查当前库的 options，不依赖 performance_schema。
SHOW CREATE TABLE `options`;
SHOW INDEX FROM `options`;

-- 3. 空 key 会被官方重建逻辑跳过；空白 key、NULL 值单独列出供核对。
-- empty_key_rows 只统计真正空字符串，不把空格字符串混入。
SELECT
    COUNT(*) AS total_rows,
    COALESCE(SUM(`key` IS NULL), 0) AS null_key_rows,
    COALESCE(SUM(`key` IS NOT NULL AND OCTET_LENGTH(`key`) = 0), 0)
        AS empty_key_rows,
    COALESCE(SUM(OCTET_LENGTH(`key`) > 0 AND OCTET_LENGTH(TRIM(`key`)) = 0), 0)
        AS whitespace_key_rows,
    COALESCE(SUM(`value` IS NULL), 0) AS null_value_rows
FROM `options`;

-- 4. 返回重复配置名；无重复时结果为空，这是正常结果。
-- row_count > 1：当前数据库排序规则下存在重名配置。
-- key_spelling_variants = 1 且 value_variants = 1：完全同名同值重复。
-- key_spelling_variants = 1 且 value_variants > 1：同名不同值。
-- key_spelling_variants > 1：大小写或尾随空格等差异被数据库视为同名，
--   Go 按原字符串去重不能消除该冲突，需要在发布前单独核对。
-- 值比较使用完整内容的 SHA-256，避免长定价 JSON 的排序截断影响统计；
-- 只返回不同值数量，不返回原值或摘要，NULL 也计为一种独立值。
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

-- 结果处理：
-- A. key 已有单列主键/唯一索引：rc.37 不触发 options 自动重建。
-- B. 缺少唯一约束、无不同值冲突：备份后发布，由主节点自动重建。
-- C. 同名不同值：沿用已确认的官方策略，重建时保留读取结果中最后一条。
-- WARNING: options 只有 key/value，没有记录时间；“最后一条”不保证是
-- 最近修改的一条。发布前必须完成备份，发布后核对模型价格和关键配置。
-- D. 空 key 会被跳过；大小写等导致的唯一键碰撞不能靠上述去重保证解决。
-- 若需要指定保留值，或处理 D 中的重名，使用 options_rc37_resolve.sql。
-- 该脚本将同名行统一为指定键名和现有值，保留重复行给启动迁移去重，
-- 不需要人工删除 options 行或自行选择“最新记录”。处理后重新执行本文件。
-- 备份至主节点完成迁移期间暂停后台配置修改，避免快照与迁移期间配置漂移。
-- 自动重建成功还会保留 options_legacy_* 原表，请先保留用于核对。
-- 预检查不能代替实际迁移；权限、表名冲突等导致迁移失败时，新版会中止启动。
