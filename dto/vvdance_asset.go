package dto

type VVDanceAssetCreateRequest struct {
	Kind          string `json:"kind"`
	ImageCategory string `json:"imageCategory,omitempty"`
	Name          string `json:"name,omitempty"`
	URL           string `json:"url"`
	MimeType      string `json:"mimeType,omitempty"`
}

type VVDanceAssetDeleteRequest struct {
	AssetIDs []string `json:"assetIds"`
}

type VVDanceAssetItem struct {
	ID            string  `json:"id"`
	AssetID       *string `json:"assetId"`
	AssetURL      *string `json:"assetUrl"`
	Name          string  `json:"name,omitempty"`
	Kind          string  `json:"kind"`
	ImageCategory string  `json:"imageCategory,omitempty"`
	MimeType      string  `json:"mimeType,omitempty"`
	Status        string  `json:"status"`
	Error         string  `json:"error,omitempty"`
	CreatedAt     int64   `json:"createdAt,omitempty"`
	UpdatedAt     int64   `json:"updatedAt,omitempty"`
}

type VVDanceAssetCreateData struct {
	Asset VVDanceAssetItem `json:"asset"`
}

type VVDanceAssetListData struct {
	Items    []VVDanceAssetItem `json:"items"`
	Page     int                `json:"page"`
	PageSize int                `json:"pageSize"`
	Total    int64              `json:"total"`
}

type VVDanceAssetDeleteData struct {
	DeletedCount int `json:"deletedCount"`
}
