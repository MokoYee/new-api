-- 渠道类型 10025 的一次性 MySQL/RDS 迁移脚本。
-- 必须在新增任何非 K23 的 10025 渠道前执行，并先禁用全部 10025 渠道、备份主库。

-- 1. 旧 10025 渠道使用 K23 的 /assets Action 端点。通用适配器不再自动追加
-- /assets，因此先把旧地址显式保存到 asset_base_url。
UPDATE `channels`
SET `base_url` = 'https://ai.k23.cn/seedance'
WHERE `type` = 10025
  AND (`base_url` IS NULL OR TRIM(`base_url`) = '');

UPDATE `channels`
SET `setting` = JSON_SET(
  CASE
    WHEN JSON_VALID(`setting`) THEN `setting`
    ELSE '{}'
  END,
  '$.asset_base_url', CONCAT(TRIM(TRAILING '/' FROM TRIM(`base_url`)), '/assets'),
  '$.asset_region', COALESCE(
    NULLIF(JSON_UNQUOTE(JSON_EXTRACT(
      CASE WHEN JSON_VALID(`setting`) THEN `setting` ELSE '{}' END,
      '$.asset_region'
    )), ''),
    'cn-beijing'
  ),
  '$.asset_project_name', COALESCE(
    NULLIF(JSON_UNQUOTE(JSON_EXTRACT(
      CASE WHEN JSON_VALID(`setting`) THEN `setting` ELSE '{}' END,
      '$.asset_project_name'
    )), ''),
    'default'
  )
)
WHERE `type` = 10025
  AND `base_url` IS NOT NULL
  AND TRIM(`base_url`) <> '';

-- 每行都必须得到非空且以 /assets 结尾的 asset_base_url。
SELECT
  `id`,
  `name`,
  `base_url`,
  JSON_UNQUOTE(JSON_EXTRACT(`setting`, '$.asset_base_url')) AS `asset_base_url`,
  JSON_UNQUOTE(JSON_EXTRACT(`setting`, '$.asset_project_name')) AS `asset_project_name`
FROM `channels`
WHERE `type` = 10025
ORDER BY `id`;

-- 2. 建立旧素材库到新素材库身份的映射。Go 服务使用
-- SHA-256(provider + NUL + identity parts) 计算这些哈希。
DROP TEMPORARY TABLE IF EXISTS `tmp_seedance_bearer_library_map`;
CREATE TEMPORARY TABLE `tmp_seedance_bearer_library_map` (
  `material_library_id` BIGINT NOT NULL,
  `old_library_key` VARCHAR(64) NOT NULL,
  `new_compatibility_hash` VARCHAR(64) NOT NULL,
  `new_library_key` VARCHAR(64) NOT NULL,
  `channel_id` BIGINT NOT NULL,
  PRIMARY KEY (`material_library_id`),
  KEY `idx_tmp_seedance_old_key` (`old_library_key`),
  KEY `idx_tmp_seedance_new_key` (`new_library_key`)
);

INSERT INTO `tmp_seedance_bearer_library_map` (
  `material_library_id`,
  `old_library_key`,
  `new_compatibility_hash`,
  `new_library_key`,
  `channel_id`
)
SELECT
  source.`material_library_id`,
  source.`old_library_key`,
  source.`new_compatibility_hash`,
  SHA2(
    CONCAT('seedance_bearer', CHAR(0), 'physical', CHAR(0), source.`new_compatibility_hash`),
    256
  ) AS `new_library_key`,
  source.`channel_id`
FROM (
  SELECT
    library_channel.`material_library_id`,
    library_channel.`old_library_key`,
    library_channel.`channel_id`,
    SHA2(
      CONCAT(
        'seedance_bearer',
        CHAR(0),
        TRIM(TRAILING '/' FROM TRIM(COALESCE(
          NULLIF(JSON_UNQUOTE(JSON_EXTRACT(channel_row.`setting`, '$.asset_base_url')), ''),
          channel_row.`base_url`
        ))),
        CHAR(0),
        COALESCE(
          NULLIF(JSON_UNQUOTE(JSON_EXTRACT(channel_row.`setting`, '$.asset_project_name')), ''),
          'default'
        ),
        CHAR(0),
        TRIM(channel_row.`key`)
      ),
      256
    ) AS `new_compatibility_hash`
  FROM (
    SELECT
      material_library.`id` AS `material_library_id`,
      material_library.`identity_hash` AS `old_library_key`,
      COALESCE(
        MIN(CASE WHEN associated_channel.`type` = 10025 THEN associated_channel.`id` END),
        MIN(CASE WHEN owner_channel.`type` = 10025 THEN owner_channel.`id` END)
      ) AS `channel_id`
    FROM `material_libraries` AS material_library
    LEFT JOIN `material_library_channels` AS association
      ON association.`material_library_id` = material_library.`id`
    LEFT JOIN `channels` AS associated_channel
      ON associated_channel.`id` = association.`channel_id`
    LEFT JOIN `channels` AS owner_channel
      ON owner_channel.`id` = material_library.`channel_id`
    WHERE material_library.`provider` = 'k23_seedance'
    GROUP BY material_library.`id`, material_library.`identity_hash`
  ) AS library_channel
  JOIN `channels` AS channel_row
    ON channel_row.`id` = library_channel.`channel_id`
   AND channel_row.`type` = 10025
   AND JSON_VALID(channel_row.`setting`)
) AS source;

-- 执行下方事务前，以下三项检查必须都为 0。
SELECT COUNT(*) AS `unmapped_old_material_library_count`
FROM `material_libraries` AS material_library
LEFT JOIN `tmp_seedance_bearer_library_map` AS mapping
  ON mapping.`material_library_id` = material_library.`id`
WHERE material_library.`provider` = 'k23_seedance'
  AND mapping.`material_library_id` IS NULL;

SELECT COUNT(*) AS `target_identity_conflict_count`
FROM `tmp_seedance_bearer_library_map` AS mapping
JOIN `material_libraries` AS existing
  ON existing.`identity_hash` = mapping.`new_library_key`
 AND existing.`id` <> mapping.`material_library_id`;

-- 首次迁移时必须为 0；非 0 表示环境中已有新 Provider 数据，需先人工合并冲突。
SELECT (
  (SELECT COUNT(*) FROM `video_assets` WHERE `provider` = 'seedance_bearer') +
  (SELECT COUNT(*) FROM `video_asset_groups` WHERE `provider` = 'seedance_bearer') +
  (SELECT COUNT(*) FROM `video_asset_bindings` WHERE `provider` = 'seedance_bearer') +
  (SELECT COUNT(*) FROM `video_asset_group_bindings` WHERE `provider` = 'seedance_bearer') +
  (SELECT COUNT(*) FROM `video_asset_fallback_groups` WHERE `provider` = 'seedance_bearer') +
  (SELECT COUNT(*) FROM `material_libraries` WHERE `provider` = 'seedance_bearer')
) AS `preexisting_new_provider_count`;

START TRANSACTION;

UPDATE `video_assets` AS asset
JOIN `tmp_seedance_bearer_library_map` AS mapping
  ON mapping.`material_library_id` = asset.`material_library_id`
SET asset.`material_library_key` = mapping.`new_library_key`
WHERE asset.`provider` = 'k23_seedance';

UPDATE `video_asset_bindings` AS binding
JOIN `tmp_seedance_bearer_library_map` AS mapping
  ON mapping.`material_library_id` = binding.`material_library_id`
SET binding.`library_key` = mapping.`new_library_key`
WHERE binding.`provider` = 'k23_seedance';

UPDATE `video_asset_group_bindings` AS binding
JOIN `tmp_seedance_bearer_library_map` AS mapping
  ON mapping.`material_library_id` = binding.`material_library_id`
SET binding.`library_key` = mapping.`new_library_key`
WHERE binding.`provider` = 'k23_seedance';

UPDATE `video_asset_fallback_groups` AS fallback_group
JOIN `tmp_seedance_bearer_library_map` AS mapping
  ON mapping.`old_library_key` = fallback_group.`library_key`
SET fallback_group.`library_key` = mapping.`new_library_key`
WHERE fallback_group.`provider` = 'k23_seedance';

UPDATE `material_libraries` AS material_library
JOIN `tmp_seedance_bearer_library_map` AS mapping
  ON mapping.`material_library_id` = material_library.`id`
SET
  material_library.`compatibility_hash` = mapping.`new_compatibility_hash`,
  material_library.`identity_hash` = mapping.`new_library_key`;

UPDATE `video_assets`
SET
  `provider` = 'seedance_bearer',
  `repair_target_provider` = CASE
    WHEN `repair_target_provider` = 'k23_seedance' THEN 'seedance_bearer'
    ELSE `repair_target_provider`
  END
WHERE `provider` = 'k23_seedance'
   OR `repair_target_provider` = 'k23_seedance';

UPDATE `video_asset_groups`
SET `provider` = 'seedance_bearer'
WHERE `provider` = 'k23_seedance';

UPDATE `video_asset_bindings`
SET `provider` = 'seedance_bearer'
WHERE `provider` = 'k23_seedance';

UPDATE `video_asset_group_bindings`
SET `provider` = 'seedance_bearer'
WHERE `provider` = 'k23_seedance';

UPDATE `video_asset_fallback_groups`
SET `provider` = 'seedance_bearer'
WHERE `provider` = 'k23_seedance';

UPDATE `material_libraries`
SET `provider` = 'seedance_bearer'
WHERE `provider` = 'k23_seedance';

UPDATE `material_library_channels`
SET `provider` = 'seedance_bearer'
WHERE `provider` = 'k23_seedance';

UPDATE `seedance_public_assets`
SET `provider` = 'seedance_bearer'
WHERE `provider` = 'k23_seedance';

UPDATE `video_visual_validation_sessions`
SET `provider` = 'seedance_bearer'
WHERE `provider` = 'k23_seedance';

COMMIT;

-- 主库校验：每项计数都必须为 0。
SELECT
  (SELECT COUNT(*) FROM `video_assets` WHERE `provider` = 'k23_seedance' OR `repair_target_provider` = 'k23_seedance') AS `video_assets_old_count`,
  (SELECT COUNT(*) FROM `video_asset_groups` WHERE `provider` = 'k23_seedance') AS `video_asset_groups_old_count`,
  (SELECT COUNT(*) FROM `video_asset_bindings` WHERE `provider` = 'k23_seedance') AS `video_asset_bindings_old_count`,
  (SELECT COUNT(*) FROM `video_asset_group_bindings` WHERE `provider` = 'k23_seedance') AS `video_asset_group_bindings_old_count`,
  (SELECT COUNT(*) FROM `video_asset_fallback_groups` WHERE `provider` = 'k23_seedance') AS `video_asset_fallback_groups_old_count`,
  (SELECT COUNT(*) FROM `material_libraries` WHERE `provider` = 'k23_seedance') AS `material_libraries_old_count`,
  (SELECT COUNT(*) FROM `material_library_channels` WHERE `provider` = 'k23_seedance') AS `material_library_channels_old_count`,
  (SELECT COUNT(*) FROM `seedance_public_assets` WHERE `provider` = 'k23_seedance') AS `seedance_public_assets_old_count`,
  (SELECT COUNT(*) FROM `video_visual_validation_sessions` WHERE `provider` = 'k23_seedance') AS `visual_validation_old_count`;

DROP TEMPORARY TABLE IF EXISTS `tmp_seedance_bearer_library_map`;

-- 3. 如果日志使用独立 LOG_DB，请在日志库单独执行最后这条语句。
-- UPDATE `video_material_logs`
-- SET `provider` = 'seedance_bearer'
-- WHERE `provider` = 'k23_seedance';
