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
