package helper

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

type videoTaskBillingContent struct {
	Type string `json:"type"`
}

type videoTaskBillingMetadata struct {
	Resolution string                    `json:"resolution"`
	Content    []videoTaskBillingContent `json:"content"`
}

type videoTaskBillingRequest struct {
	Resolution string                    `json:"resolution"`
	Duration   *int                      `json:"duration"`
	Content    []videoTaskBillingContent `json:"content"`
	Metadata   *videoTaskBillingMetadata `json:"metadata"`
}

// requiresTieredVideoTaskBilling 以对外协议和兼容渠道能力判定动态视频计费，
// 避免依赖模型名称，使后续新增模型版本无需修改计费入口。
func requiresTieredVideoTaskBilling(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c != nil && c.Request != nil && relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) {
		return true
	}
	if info == nil || info.ChannelMeta == nil {
		return false
	}
	return info.ChannelType == constant.ChannelTypeTurboVideo ||
		info.ChannelType == constant.ChannelTypeVVDance ||
		info.ChannelType == constant.ChannelTypeECloudDance ||
		info.ChannelType == constant.ChannelTypeBytePlusDance ||
		info.ChannelType == constant.ChannelTypeSeedanceBearer || info.ChannelType == constant.ChannelTypeAIPing ||
		info.ChannelType == constant.ChannelTypeDXSeedance || info.ChannelType == constant.ChannelTypeSophnet || info.ChannelType == constant.ChannelTypeMLSVNEX || info.ChannelType == constant.ChannelTypeLumlum
}

// PrepareVideoTaskBillingRequest 提取与渠道无关的视频计费维度，并只保留计费必需字段。
// 完整提示词和素材地址不能进入异步任务快照，避免任务表膨胀和敏感信息重复存储。
func PrepareVideoTaskBillingRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
	if c == nil || c.Request == nil || info == nil {
		return nil
	}
	if !requiresTieredVideoTaskBilling(c, info) {
		return nil
	}
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if strings.HasPrefix(contentType, "multipart/") {
		return nil
	}

	var request videoTaskBillingRequest
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		return fmt.Errorf("parse video billing request: %w", err)
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}

	resolution := request.Resolution
	contents := request.Content
	if request.Metadata != nil {
		if strings.TrimSpace(resolution) == "" {
			resolution = request.Metadata.Resolution
		}
		if len(contents) == 0 {
			contents = request.Metadata.Content
		}
	}
	resolution = strings.ToLower(strings.TrimSpace(resolution))
	hasVideo := false
	for _, content := range contents {
		if strings.EqualFold(strings.TrimSpace(content.Type), "video_url") {
			hasVideo = true
			break
		}
	}

	info.TaskRelayInfo.BillingResolution = resolution
	info.TaskRelayInfo.BillingInputHasVideo = common.GetPointer(hasVideo)
	if request.Duration != nil {
		info.TaskRelayInfo.BillingDuration = *request.Duration
	}

	body, err := common.Marshal(relaycommon.VideoTaskBillingInput{
		Resolution:    resolution,
		Duration:      float64(info.TaskRelayInfo.BillingDuration),
		InputHasVideo: hasVideo,
	})
	if err != nil {
		return fmt.Errorf("build video billing request: %w", err)
	}
	info.BillingRequestInput = &billingexpr.RequestInput{Body: body}
	return nil
}
