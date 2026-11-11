// Package mlsvnex 定义马栏山网关两代 Seedance 的私有路由，不改变平台公开协议。
package mlsvnex

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/pkg/seedancebearer"
)

// Profile 由渠道完整 Base URL 确定；一个渠道只绑定一个版本，轮询无需猜测模型。
type Profile struct {
	BaseURL    string
	Model      string
	SubmitPath string
	FetchPath  string
	Is25       bool
}

// ResolveProfile 只接受文档明确的服务路径；域名始终来自渠道配置。
func ResolveProfile(value string) (Profile, error) {
	baseURL, err := seedancebearer.NormalizeHTTPSBaseURL(value)
	if err != nil {
		return Profile{}, err
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return Profile{}, err
	}
	p := Profile{BaseURL: baseURL}
	switch {
	case strings.HasSuffix(parsed.Path, "/seedance2FromBot:1.1"):
		p.Model = "seedance2FromBot"
		p.SubmitPath = "/api/v3/contents/generations/tasks"
		p.FetchPath = "/getTasks"
	case strings.HasSuffix(parsed.Path, "/seedance-2-5FromBot:1.1"):
		p.Is25 = true
		p.Model = "doubao-seedance-2-5-bot-THD"
		p.SubmitPath = "/ark/api/v3/contents/generations/tasks"
		p.FetchPath = "/ark/api/v3/contents/generations/tasksGet"
	default:
		return Profile{}, fmt.Errorf("base URL must end with /seedance2FromBot:1.1 or /seedance-2-5FromBot:1.1")
	}
	return p, nil
}

// MaterialPath 将统一 Action 转为文档中的私有路径，不拼接未经确认的接口。
func (p Profile) MaterialPath(action string) (string, error) {
	if p.Is25 {
		switch action {
		case "CreateAssetGroup":
			return "/assetGroupCreate", nil
		case "UpdateAssetGroup":
			return "/assetGroupUpdate", nil
		case "DeleteAssetGroup":
			return "/assetGroupDelete", nil
		case "CreateAsset":
			return "/assetCreate", nil
		case "GetAsset":
			return "/assetGet", nil
		case "UpdateAsset":
			return "/assetUpdate", nil
		case "DeleteAsset":
			return "/assetDelete", nil
		}
	} else {
		switch action {
		case "CreateAssetGroup":
			return "/lcreateAssetGroup", nil
		case "DeleteAssetGroup":
			return "/ldeleteAssetGroup", nil
		case "CreateAsset":
			return "/createAsset", nil
		case "GetAsset":
			return "/getAsset", nil
		case "UpdateAsset":
			return "/updateAsset", nil
		case "DeleteAsset":
			return "/deleteAsset", nil
		}
	}
	return "", fmt.Errorf("material operation is not supported")
}
