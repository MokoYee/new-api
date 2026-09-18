-- rc.37 发布前 options 原始行备份，仅用于 MySQL 5.7.8+ / RDS MySQL。
-- 先执行 options_rc37_preflight.sql，确认选中应用主库并保存 SHOW CREATE TABLE 结果。
-- WARNING: 本文件会在当前数据库创建备份表，由运维发布前手动执行。
-- 不修改/删除 options，不执行去重；配置值可能含密钥，请按主库权限保护备份。
-- 备份至主节点完成迁移期间暂停后台配置修改。

-- 分开建表与复制，兼容 MySQL 5.7 开启 GTID 一致性检查的场景。
-- LIKE 保留原表列和索引；没有唯一键的原表，其重复行也能完整备份。
-- 任一步报错立即停止；表名已存在时先核对旧备份，不要覆盖或删除。
CREATE TABLE `options_backup_rc37_20260918` LIKE `options`;

-- 以下语句在同一连接中执行；非空备份不会重复追加数据。
SET @rc37_existing_backup_rows = NULL;
START TRANSACTION;
SELECT COUNT(*) INTO @rc37_existing_backup_rows
FROM `options_backup_rc37_20260918`;

INSERT INTO `options_backup_rc37_20260918` (`key`, `value`)
SELECT `key`, `value`
FROM `options`
WHERE @rc37_existing_backup_rows = 0;

SELECT ROW_COUNT() AS inserted_backup_rows;
COMMIT;

-- 在配置未变更的前提下，两边行数应相同；仅核对数量，不输出配置值。
SELECT
    (SELECT COUNT(*) FROM `options`) AS source_rows,
    (SELECT COUNT(*) FROM `options_backup_rc37_20260918`) AS backup_rows;

-- 备份表保留到发布验证和配置核对完成，不随本脚本自动删除。
-- 不要直接把旧结构备份覆盖线上 options；回滚前先确认应用版本和唯一键要求。
