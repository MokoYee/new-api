package helper

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

type seedanceLegacyPricingProfile struct {
	standardWithoutVideo float64
	standardWithVideo    float64
	highWithoutVideo     float64
	highWithVideo        float64
	ultraWithoutVideo    float64
	ultraWithVideo       float64
}

func (p seedanceLegacyPricingProfile) ratio(resolution string, hasVideo bool) float64 {
	switch resolution {
	case "1080p":
		if p.highWithoutVideo > 0 && p.highWithVideo > 0 {
			if hasVideo {
				return p.highWithVideo
			}
			return p.highWithoutVideo
		}
	case "4k":
		if p.ultraWithoutVideo > 0 && p.ultraWithVideo > 0 {
			if hasVideo {
				return p.ultraWithVideo
			}
			return p.ultraWithoutVideo
		}
	}
	if hasVideo {
		return p.standardWithVideo
	}
	return p.standardWithoutVideo
}

// LegacySeedanceBillingRatios 保留尚未迁移到表达式计费模型的历史价格语义。
// 新模型启用 tiered_expr 后不会调用这里，防止表达式价格与旧倍率重复叠加。
func LegacySeedanceBillingRatios(info *relaycommon.RelayInfo) map[string]float64 {
	if info == nil || info.TaskRelayInfo == nil || info.TaskRelayInfo.BillingInputHasVideo == nil {
		return nil
	}
	profile, ok := legacySeedancePricingProfile(info.ChannelType, info.UpstreamModelName)
	if !ok {
		return nil
	}
	return map[string]float64{
		"param_ratio": profile.ratio(info.TaskRelayInfo.BillingResolution, *info.TaskRelayInfo.BillingInputHasVideo),
	}
}

func legacySeedancePricingProfile(channelType int, modelName string) (seedanceLegacyPricingProfile, bool) {
	modelName = strings.ToLower(strings.TrimSpace(modelName))
	switch channelType {
	case constant.ChannelTypeTurboVideo:
		switch modelName {
		case "dreamina-seedance-2-0", "dreamina-seedance-2-0-260128":
			return seedanceLegacyPricingProfile{
				standardWithoutVideo: 7.0 / 4.3,
				standardWithVideo:    1,
				highWithoutVideo:     7.7 / 4.3,
				highWithVideo:        4.7 / 4.3,
				ultraWithoutVideo:    4.0 / 4.3,
				ultraWithVideo:       2.4 / 4.3,
			}, true
		case "dreamina-seedance-2-0-fast", "dreamina-seedance-2-0-fast-260128":
			return seedanceLegacyPricingProfile{standardWithoutVideo: 5.6 / 3.3, standardWithVideo: 1}, true
		case "dreamina-seedance-2-0-mini", "dreamina-seedance-2-0-mini-260615":
			return seedanceLegacyPricingProfile{standardWithoutVideo: 3.5 / 2.1, standardWithVideo: 1}, true
		}
	case constant.ChannelTypeVVDance:
		switch modelName {
		case "doubao-seedance-2-0-260128":
			return seedanceLegacyPricingProfile{
				standardWithoutVideo: 0.046 / 0.051,
				standardWithVideo:    0.028 / 0.051,
				highWithoutVideo:     1,
				highWithVideo:        0.031 / 0.051,
			}, true
		case "doubao-seedance-2-0-fast-260128":
			return seedanceLegacyPricingProfile{standardWithoutVideo: 1, standardWithVideo: 0.022 / 0.037}, true
		case "doubao-seedance-2-0-mini-260615":
			return seedanceLegacyPricingProfile{standardWithoutVideo: 1, standardWithVideo: 0.014 / 0.023}, true
		case "dreamina-seedance-2-0-260128":
			return seedanceLegacyPricingProfile{
				standardWithoutVideo: 7.0 / 7.7,
				standardWithVideo:    4.3 / 7.7,
				highWithoutVideo:     1,
				highWithVideo:        4.7 / 7.7,
			}, true
		case "dreamina-seedance-2-0-fast-260128":
			return seedanceLegacyPricingProfile{standardWithoutVideo: 1, standardWithVideo: 3.3 / 5.6}, true
		case "dreamina-seedance-2-0-mini-260615":
			return seedanceLegacyPricingProfile{standardWithoutVideo: 1, standardWithVideo: 2.1 / 3.5}, true
		}
	}
	return seedanceLegacyPricingProfile{}, false
}
