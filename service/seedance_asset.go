package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/tidwall/gjson"
)

const (
	defaultSeedanceAssetBaseURL = "https://asset.zlhub.cn"
	defaultSeedanceAssetTimeout = 30 * time.Second
)

type SeedanceAssetClient struct {
	BaseURL     string
	AccessToken string
	HTTPClient  *http.Client
	Timeout     time.Duration
}

type SeedanceAssetUpstreamResponse struct {
	HTTPStatus int
	TrackId    string
	Body       []byte
}

func NewSeedanceAssetClientFromEnv() (*SeedanceAssetClient, error) {
	token := strings.TrimSpace(os.Getenv("SEEDANCE_ASSET_ACCESS_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("ZLHUB_ASSET_AUTH"))
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv("ZLHUB_ASSET_TOKEN"))
	}
	if token == "" {
		return nil, fmt.Errorf("seedance asset access token is not configured")
	}

	baseURL := strings.TrimSpace(os.Getenv("SEEDANCE_ASSET_BASE_URL"))
	if baseURL == "" {
		baseURL = defaultSeedanceAssetBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")

	timeout := defaultSeedanceAssetTimeout
	if raw := strings.TrimSpace(os.Getenv("SEEDANCE_ASSET_TIMEOUT_SECONDS")); raw != "" {
		parsed, err := time.ParseDuration(raw + "s")
		if err != nil {
			return nil, fmt.Errorf("invalid SEEDANCE_ASSET_TIMEOUT_SECONDS: %w", err)
		}
		if parsed > 0 {
			timeout = parsed
		}
	}

	client := GetHttpClient()
	if client == nil {
		client = http.DefaultClient
	}
	return &SeedanceAssetClient{
		BaseURL:     baseURL,
		AccessToken: token,
		HTTPClient:  client,
		Timeout:     timeout,
	}, nil
}

func (c *SeedanceAssetClient) UploadSync(ctx context.Context, req dto.SeedanceAssetRequest) (*SeedanceAssetUpstreamResponse, error) {
	return c.postJSON(ctx, "/api/asset/upload/sync", req)
}

func (c *SeedanceAssetClient) UploadAsync(ctx context.Context, req dto.SeedanceAssetRequest) (*SeedanceAssetUpstreamResponse, error) {
	return c.postJSON(ctx, "/api/asset/upload/async", req)
}

func (c *SeedanceAssetClient) GetTask(ctx context.Context, taskId string) (*SeedanceAssetUpstreamResponse, error) {
	if strings.TrimSpace(taskId) == "" {
		return nil, fmt.Errorf("task_id is required")
	}
	return c.do(ctx, http.MethodGet, "/api/task/"+url.PathEscape(taskId), nil)
}

func (c *SeedanceAssetClient) postJSON(ctx context.Context, path string, payload any) (*SeedanceAssetUpstreamResponse, error) {
	body, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, http.MethodPost, path, bytes.NewReader(body))
}

func (c *SeedanceAssetClient) do(ctx context.Context, method, path string, body io.Reader) (*SeedanceAssetUpstreamResponse, error) {
	if c == nil {
		return nil, fmt.Errorf("seedance asset client is nil")
	}
	trackId, err := newSeedanceAssetTrackID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("X-Access-Token", c.AccessToken)
	httpReq.Header.Set("X-Track-Id", trackId)
	if method == http.MethodPost {
		httpReq.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return &SeedanceAssetUpstreamResponse{
		HTTPStatus: resp.StatusCode,
		TrackId:    trackId,
		Body:       respBody,
	}, nil
}

func newSeedanceAssetTrackID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func ExtractSeedanceAssetUrls(body []byte) []string {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	candidates := []string{
		"items.#.asset_url",
		"result.items.#.asset_url",
		"data.items.#.asset_url",
		"data.result.items.#.asset_url",
	}
	seen := map[string]struct{}{}
	var urls []string
	for _, path := range candidates {
		result := gjson.GetBytes(body, path)
		if !result.Exists() || !result.IsArray() {
			continue
		}
		result.ForEach(func(_, value gjson.Result) bool {
			url := strings.TrimSpace(value.String())
			if url != "" {
				if _, ok := seen[url]; !ok {
					seen[url] = struct{}{}
					urls = append(urls, url)
				}
			}
			return true
		})
	}
	return urls
}

func SeedanceAssetTaskID(body []byte) string {
	for _, path := range []string{"task_id", "data.task_id", "result.task_id", "result.review_batch_id", "data.result.review_batch_id"} {
		if value := strings.TrimSpace(gjson.GetBytes(body, path).String()); value != "" {
			return value
		}
	}
	return ""
}

func SeedanceAssetStatus(body []byte) string {
	for _, path := range []string{"status", "data.status"} {
		if value := strings.TrimSpace(gjson.GetBytes(body, path).String()); value != "" {
			return value
		}
	}
	return ""
}

func SeedanceAssetCode(body []byte) int64 {
	for _, path := range []string{"code", "data.code"} {
		result := gjson.GetBytes(body, path)
		if result.Exists() {
			return result.Int()
		}
	}
	return 0
}
