package ali

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/gin-gonic/gin"
)

func oaiFormEdit2WanxImageEdit(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (*AliImageRequest, error) {
	count, err := request.ImageCount(true)
	if err != nil {
		return nil, err
	}
	var imageRequest AliImageRequest
	imageRequest.Model = request.Model
	imageRequest.ResponseFormat = request.ResponseFormat
	wanInput := WanImageInput{
		Prompt: request.Prompt,
	}

	if err := common.UnmarshalBodyReusable(c, &wanInput); err != nil {
		return nil, err
	}
	if wanInput.Images, err = getImageBase64sFromForm(c, "image"); err != nil {
		return nil, fmt.Errorf("get image base64s from form failed: %w", err)
	}
	imageRequest.Input = wanInput
	imageRequest.Parameters = AliImageParameters{
		N: common.GetPointer(uint(count)),
	}
	if request.BillingParameters != nil {
		imageRequest.Parameters.PromptExtend = request.BillingParameters.PromptExtend
	}

	return &imageRequest, nil
}

func isOldWanModel(modelName string) bool {
	modelName = strings.ToLower(strings.TrimSpace(modelName))
	// 仅已知旧协议系列使用 images 字段，避免将未来版本误判为旧协议。
	for _, prefix := range []string{"wanx", "wan2.0-", "wan2.1-", "wan2.2-", "wan2.5-"} {
		if strings.Contains(modelName, prefix) {
			return true
		}
	}
	return false
}

func isWanModel(modelName string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(modelName)), "wan")
}
