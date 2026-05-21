package ali

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func TestConvertToAliRequestHappyHorseNativeInput(t *testing.T) {
	body := []byte(`{
		"model": "happyhorse-1.0-r2v",
		"input": {
			"prompt": "[Image 1]中的人物挥手",
			"media": [
				{"type": "reference_image", "url": "https://example.com/1.jpg"},
				{"type": "reference_image", "url": "https://example.com/2.jpg"}
			]
		},
		"parameters": {
			"resolution": "720P",
			"ratio": "16:9",
			"duration": 3,
			"watermark": false
		}
	}`)

	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(&relaycommon.RelayInfo{}, req)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}

	if aliReq.Model != "happyhorse-1.0-r2v" {
		t.Fatalf("model = %q", aliReq.Model)
	}
	if aliReq.Input.Prompt != "[Image 1]中的人物挥手" {
		t.Fatalf("prompt = %q", aliReq.Input.Prompt)
	}
	if len(aliReq.Input.Media) != 2 {
		t.Fatalf("media length = %d", len(aliReq.Input.Media))
	}
	if aliReq.Input.Media[0].Type != "reference_image" || aliReq.Input.Media[0].URL != "https://example.com/1.jpg" {
		t.Fatalf("unexpected first media: %+v", aliReq.Input.Media[0])
	}
	if aliReq.Parameters.Resolution != "720P" {
		t.Fatalf("resolution = %q", aliReq.Parameters.Resolution)
	}
	if aliReq.Parameters.Ratio != "16:9" {
		t.Fatalf("ratio = %q", aliReq.Parameters.Ratio)
	}
	if aliReq.Parameters.Watermark == nil || *aliReq.Parameters.Watermark {
		t.Fatalf("watermark = %v", aliReq.Parameters.Watermark)
	}

	bodyBytes, err := common.Marshal(aliReq)
	if err != nil {
		t.Fatalf("marshal ali request: %v", err)
	}
	bodyText := string(bodyBytes)
	if !strings.Contains(bodyText, `"watermark":false`) {
		t.Fatalf("watermark false omitted: %s", bodyText)
	}
}

func TestTaskSubmitReqHasImageDetectsHappyHorseMedia(t *testing.T) {
	body := []byte(`{
		"model": "happyhorse-1.0-i2v",
		"input": {
			"prompt": "让图片动起来",
			"media": [
				{"type": "input_image", "url": "https://example.com/input.jpg"}
			]
		}
	}`)

	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	if !req.HasImage() {
		t.Fatal("expected input.media to be treated as image input")
	}
}

func TestHappyHorseModelsAreListed(t *testing.T) {
	for _, model := range []string{
		"happyhorse-1.0-t2v",
		"happyhorse-1.0-i2v",
		"happyhorse-1.0-r2v",
		"happyhorse-1.0-video-edit",
	} {
		found := false
		for _, listed := range ModelList {
			if listed == model {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("model %q is not listed", model)
		}
	}
}
