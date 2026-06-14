package dto

type SeedanceAssetRequest struct {
	Images    []string `json:"images"`
	AssetType string   `json:"asset_type,omitempty"`
}

type SeedanceAssetProxyResponse struct {
	TrackId   string   `json:"track_id"`
	Mode      string   `json:"mode"`
	Code      int64    `json:"code,omitempty"`
	Status    string   `json:"status,omitempty"`
	TaskId    string   `json:"task_id,omitempty"`
	AssetUrls []string `json:"asset_urls,omitempty"`
}
