package ali

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/pkg/errors"
)

const (
	wan3DefaultResolution = "1080P"
	wan3DefaultRatio      = "adaptive"
	wan3DefaultDuration   = 5
	wan3SmartDuration     = -1
	wan3MinDuration       = 2
	wan3MaxDuration       = 30
	wan3MaxReferenceImage = 10
	wan3MaxReferenceVideo = 5
	wan3MaxReferenceAudio = 5
)

// isWan3XModel 识别 wan3.<数字>-video 及其正式版/预览版后缀。
// 只允许在完整的 -video 标记后出现连字符后缀，避免误匹配相似模型名。
func isWan3XModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	const prefix = "wan3."
	const videoMarker = "-video"
	if !strings.HasPrefix(model, prefix) {
		return false
	}
	modelVersion := strings.TrimPrefix(model, prefix)
	markerIndex := strings.Index(modelVersion, videoMarker)
	if markerIndex <= 0 {
		return false
	}
	version := modelVersion[:markerIndex]
	modelSuffix := modelVersion[markerIndex+len(videoMarker):]
	if modelSuffix != "" && (!strings.HasPrefix(modelSuffix, "-") || len(modelSuffix) == 1) {
		return false
	}
	if version == "" {
		return false
	}
	for _, char := range version {
		if !unicode.IsDigit(char) {
			return false
		}
	}
	return true
}

func wan3SizeParameters(size string) (resolution string, ratio string, ok bool) {
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(size)), "x", "*")
	switch normalized {
	case "832*480":
		return "480P", "16:9", true
	case "480*832":
		return "480P", "9:16", true
	case "624*624":
		return "480P", "1:1", true
	default:
		return wan27SizeParameters(normalized)
	}
}

func normalizeWan3Request(aliReq *AliVideoRequest, req relaycommon.TaskSubmitReq) error {
	if !isWan3XModel(aliReq.Model) {
		return nil
	}
	if aliReq.Parameters == nil {
		aliReq.Parameters = &AliVideoParameters{}
	}

	if req.Input != nil {
		inputBytes, err := common.Marshal(req.Input)
		if err != nil {
			return errors.Wrap(err, "marshal Wan 3.x input failed")
		}
		if err := common.Unmarshal(inputBytes, &aliReq.Input); err != nil {
			return errors.Wrap(err, "unmarshal Wan 3.x input failed")
		}
	}
	if req.Parameters != nil {
		parametersBytes, err := common.Marshal(req.Parameters)
		if err != nil {
			return errors.Wrap(err, "marshal Wan 3.x parameters failed")
		}
		if err := common.Unmarshal(parametersBytes, aliReq.Parameters); err != nil {
			return errors.Wrap(err, "unmarshal Wan 3.x parameters failed")
		}
	}

	if len(aliReq.Input.Media) == 0 {
		legacyFrames := make([]string, 0, 2)
		if image := strings.TrimSpace(req.Image); image != "" {
			legacyFrames = append(legacyFrames, image)
		}
		for _, image := range req.Images {
			if image = strings.TrimSpace(image); image != "" {
				legacyFrames = append(legacyFrames, image)
			}
		}
		if len(legacyFrames) == 0 {
			if inputReference := strings.TrimSpace(req.InputReference); inputReference != "" {
				legacyFrames = append(legacyFrames, inputReference)
			}
		}
		if len(legacyFrames) > 2 {
			return fmt.Errorf("Wan 3.x legacy image fields support at most first and last frames; use input.media for reference images")
		}
		if len(legacyFrames) > 0 {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{Type: "first_frame", URL: legacyFrames[0]})
		}
		if len(legacyFrames) == 2 {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{Type: "last_frame", URL: legacyFrames[1]})
		}
	}

	if strings.TrimSpace(aliReq.Input.Prompt) == "" && len(aliReq.Input.Media) == 0 {
		return fmt.Errorf("Wan 3.x requires input.prompt or input.media")
	}
	if err := validateWan3Media(aliReq.Input.Media); err != nil {
		return err
	}

	if aliReq.Parameters.Size != "" {
		resolution, ratio, mapped := wan3SizeParameters(aliReq.Parameters.Size)
		if !mapped {
			return fmt.Errorf("invalid Wan 3.x size: %s", aliReq.Parameters.Size)
		}
		if strings.TrimSpace(aliReq.Parameters.Resolution) == "" {
			aliReq.Parameters.Resolution = resolution
		}
		if strings.TrimSpace(aliReq.Parameters.Ratio) == "" {
			aliReq.Parameters.Ratio = ratio
		}
	}
	aliReq.Parameters.Size = ""

	resolution := strings.ToUpper(strings.TrimSpace(aliReq.Parameters.Resolution))
	if resolution == "" {
		resolution = wan3DefaultResolution
	} else if !strings.HasSuffix(resolution, "P") {
		resolution += "P"
	}
	switch resolution {
	case "480P", "720P", "1080P":
		aliReq.Parameters.Resolution = resolution
	default:
		return fmt.Errorf("Wan 3.x resolution must be 480P, 720P, or 1080P")
	}

	ratio := strings.ToLower(strings.TrimSpace(aliReq.Parameters.Ratio))
	if ratio == "" {
		ratio = wan3DefaultRatio
	}
	switch ratio {
	case "adaptive", "16:9", "9:16", "1:1", "4:3", "3:4":
		aliReq.Parameters.Ratio = ratio
	default:
		return fmt.Errorf("Wan 3.x ratio must be adaptive, 16:9, 9:16, 1:1, 4:3, or 3:4")
	}

	if aliReq.Parameters.Duration == 0 {
		aliReq.Parameters.Duration = wan3DefaultDuration
	}
	if aliReq.Parameters.Duration != wan3SmartDuration &&
		(aliReq.Parameters.Duration < wan3MinDuration || aliReq.Parameters.Duration > wan3MaxDuration) {
		return fmt.Errorf("Wan 3.x duration must be -1 or between %d and %d seconds", wan3MinDuration, wan3MaxDuration)
	}
	if aliReq.Parameters.Seed != nil && (*aliReq.Parameters.Seed < 0 || *aliReq.Parameters.Seed > math.MaxInt32) {
		return fmt.Errorf("Wan 3.x seed must be between 0 and 2147483647")
	}
	// Wan 3.x 只发送新协议字段，避免旧参数被上游拒绝。
	aliReq.Input.ImgURL = ""
	aliReq.Input.FirstFrameURL = ""
	aliReq.Input.LastFrameURL = ""
	aliReq.Input.AudioURL = ""
	aliReq.Input.NegativePrompt = ""
	aliReq.Input.Template = ""
	for index := range aliReq.Input.Media {
		aliReq.Input.Media[index].Type = strings.ToLower(strings.TrimSpace(aliReq.Input.Media[index].Type))
		aliReq.Input.Media[index].URL = strings.TrimSpace(aliReq.Input.Media[index].URL)
		aliReq.Input.Media[index].ReferenceVoice = ""
	}
	aliReq.Parameters.AudioSetting = ""
	return nil
}

func validateWan3Media(media []AliVideoMedia) error {
	counts := make(map[string]int)
	hasFrameMode := false
	hasReferenceMode := false
	for index, item := range media {
		mediaType := strings.ToLower(strings.TrimSpace(item.Type))
		if strings.TrimSpace(item.URL) == "" {
			return fmt.Errorf("Wan 3.x input.media[%d].url is required", index)
		}
		switch mediaType {
		case "first_frame", "last_frame":
			hasFrameMode = true
		case "reference_image", "reference_video", "reference_audio", "file", "link":
			hasReferenceMode = true
		default:
			return fmt.Errorf("Wan 3.x input.media[%d].type is unsupported: %s", index, item.Type)
		}
		counts[mediaType]++
	}

	if hasFrameMode && hasReferenceMode {
		return fmt.Errorf("Wan 3.x first_frame/last_frame cannot be mixed with reference media, file, or link")
	}
	if counts["first_frame"] > 1 || counts["last_frame"] > 1 {
		return fmt.Errorf("Wan 3.x supports at most one first_frame and one last_frame")
	}
	if counts["last_frame"] > 0 && counts["first_frame"] == 0 {
		return fmt.Errorf("Wan 3.x last_frame requires first_frame")
	}
	if counts["reference_image"] > wan3MaxReferenceImage {
		return fmt.Errorf("Wan 3.x supports at most %d reference images", wan3MaxReferenceImage)
	}
	if counts["reference_video"] > wan3MaxReferenceVideo {
		return fmt.Errorf("Wan 3.x supports at most %d reference videos", wan3MaxReferenceVideo)
	}
	if counts["reference_audio"] > wan3MaxReferenceAudio {
		return fmt.Errorf("Wan 3.x supports at most %d reference audio files", wan3MaxReferenceAudio)
	}
	if counts["file"] > 1 || counts["link"] > 1 || (counts["file"] > 0 && counts["link"] > 0) {
		return fmt.Errorf("Wan 3.x supports one file or one link, but not both")
	}
	return nil
}
