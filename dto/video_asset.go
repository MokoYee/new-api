package dto

import "strings"

type VideoAssetCreateRequest struct {
	Model       string   `json:"model"`
	AssetType   string   `json:"asset_type,omitempty"`
	URL         string   `json:"url,omitempty"`
	URLs        []string `json:"urls,omitempty"`
	Name        string   `json:"name,omitempty"`
	GroupID     string   `json:"group_id,omitempty"`
	Description string   `json:"description,omitempty"`
}

func (r VideoAssetCreateRequest) SourceURLs() []string {
	var urls []string
	if len(r.URLs) > 0 {
		for _, url := range r.URLs {
			url = strings.TrimSpace(url)
			if url != "" {
				urls = append(urls, url)
			}
		}
		return urls
	}
	if url := strings.TrimSpace(r.URL); url != "" {
		return []string{url}
	}
	return nil
}

type VideoAssetResponse struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	Status      string `json:"status"`
	AssetType   string `json:"asset_type,omitempty"`
	Model       string `json:"model,omitempty"`
	ChannelID   int    `json:"channel_id,omitempty"`
	Provider    string `json:"provider,omitempty"`
	UpstreamURL string `json:"upstream_url,omitempty"`
	Error       string `json:"error,omitempty"`
	CreatedAt   int64  `json:"created_at,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
}
