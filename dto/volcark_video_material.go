package dto

// VolcArkResponseMetadata 描述火山方舟 Action 风格响应的固定元数据。
type VolcArkResponseMetadata struct {
	RequestID string                `json:"RequestId"`
	Action    string                `json:"Action"`
	Version   string                `json:"Version"`
	Service   string                `json:"Service"`
	Region    string                `json:"Region"`
	Error     *VolcArkResponseError `json:"Error,omitempty"`
}

type VolcArkResponseError struct {
	Code    string                    `json:"Code"`
	Message string                    `json:"Message"`
	Data    *VolcArkResponseErrorData `json:"Data,omitempty"`
}

// VolcArkResponseErrorData 描述官方错误模板中的资源参数，内容只使用客户端可见的资源标识。
type VolcArkResponseErrorData struct {
	Parameter       string `json:"__Message.parameter"`
	ResourceContent string `json:"__Message.resourceContent"`
	ResourceType    string `json:"__Message.resourceType"`
}

type VolcArkResponse[T any] struct {
	ResponseMetadata VolcArkResponseMetadata `json:"ResponseMetadata"`
	Result           T                       `json:"Result"`
}

type VolcArkErrorResponse struct {
	ResponseMetadata VolcArkResponseMetadata `json:"ResponseMetadata"`
}

type VolcArkIDResult struct {
	ID string `json:"Id"`
}

type VolcArkEmptyResult struct{}

type VolcArkAssetModeration struct {
	Strategy string `json:"Strategy"`
}

type VolcArkCreateAssetGroupRequest struct {
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	GroupType   string `json:"GroupType,omitempty"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type VolcArkAssetGroupFilter struct {
	GroupIDs  []string `json:"GroupIds,omitempty"`
	Name      string   `json:"Name,omitempty"`
	GroupType string   `json:"GroupType,omitempty"`
}

type VolcArkListAssetGroupsRequest struct {
	Filter      VolcArkAssetGroupFilter `json:"Filter,omitempty"`
	PageNumber  *int                    `json:"PageNumber,omitempty"`
	PageSize    *int                    `json:"PageSize,omitempty"`
	SortBy      string                  `json:"SortBy,omitempty"`
	SortOrder   string                  `json:"SortOrder,omitempty"`
	ProjectName string                  `json:"ProjectName,omitempty"`
}

type VolcArkGetAssetGroupRequest struct {
	ID          string `json:"Id"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type VolcArkUpdateAssetGroupRequest struct {
	ID          string  `json:"Id"`
	Name        *string `json:"Name,omitempty"`
	Description *string `json:"Description,omitempty"`
	ProjectName string  `json:"ProjectName,omitempty"`
}

type VolcArkDeleteAssetGroupRequest struct {
	ID          string `json:"Id"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type VolcArkCreateAssetRequest struct {
	GroupID     string `json:"GroupId,omitempty"`
	Name        string `json:"Name,omitempty"`
	URL         string `json:"URL"`
	AssetType   string `json:"AssetType,omitempty"`
	ProjectName string `json:"ProjectName,omitempty"`
	// Model 由部分客户端随素材请求附带；素材接口不使用该字段，渠道仍由素材组绑定决定。
	Model string `json:"model,omitempty"`
}

type VolcArkAssetFilter struct {
	GroupIDs  []string `json:"GroupIds,omitempty"`
	GroupType string   `json:"GroupType,omitempty"`
	Statuses  []string `json:"Statuses,omitempty"`
	Name      string   `json:"Name,omitempty"`
}

type VolcArkListAssetsRequest struct {
	Filter      VolcArkAssetFilter `json:"Filter,omitempty"`
	PageNumber  *int               `json:"PageNumber,omitempty"`
	PageSize    *int               `json:"PageSize,omitempty"`
	SortBy      string             `json:"SortBy,omitempty"`
	SortOrder   string             `json:"SortOrder,omitempty"`
	ProjectName string             `json:"ProjectName,omitempty"`
}

type VolcArkGetAssetRequest struct {
	ID          string `json:"Id"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type VolcArkUpdateAssetRequest struct {
	ID          string  `json:"Id"`
	Name        *string `json:"Name,omitempty"`
	ProjectName string  `json:"ProjectName,omitempty"`
}

type VolcArkDeleteAssetRequest struct {
	ID          string `json:"Id"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type VolcArkCreateVisualValidateSessionRequest struct {
	CallbackURL string `json:"CallbackURL"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type VolcArkCreateVisualValidateSessionResult struct {
	BytedToken  string `json:"BytedToken"`
	H5Link      string `json:"H5Link"`
	CallbackURL string `json:"CallbackURL"`
}

type VolcArkGetVisualValidateResultRequest struct {
	BytedToken  string `json:"BytedToken"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type VolcArkGetVisualValidateResultResult struct {
	GroupID string `json:"GroupId"`
}

type VolcArkAssetGroupItem struct {
	ID          string `json:"Id"`
	Name        string `json:"Name"`
	Title       string `json:"Title,omitempty"`
	Description string `json:"Description,omitempty"`
	GroupType   string `json:"GroupType"`
	ProjectName string `json:"ProjectName"`
	CreateTime  string `json:"CreateTime"`
	UpdateTime  string `json:"UpdateTime"`
}

type VolcArkListAssetGroupsResult struct {
	Items      []VolcArkAssetGroupItem `json:"Items"`
	TotalCount int64                   `json:"TotalCount"`
	PageNumber int                     `json:"PageNumber"`
	PageSize   int                     `json:"PageSize"`
}

type VolcArkAssetItem struct {
	ID          string                      `json:"Id"`
	Name        string                      `json:"Name,omitempty"`
	URL         string                      `json:"URL"`
	AssetType   string                      `json:"AssetType"`
	GroupID     string                      `json:"GroupId,omitempty"`
	Status      string                      `json:"Status"`
	Moderation  VolcArkAssetModeration      `json:"Moderation"`
	Error       VolcArkAssetProcessingError `json:"Error"`
	CreateTime  string                      `json:"CreateTime"`
	UpdateTime  string                      `json:"UpdateTime,omitempty"`
	ProjectName string                      `json:"ProjectName,omitempty"`
}

type VolcArkAssetProcessingError struct {
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

type VolcArkListAssetsResult struct {
	Items      []VolcArkAssetItem `json:"Items"`
	TotalCount int64              `json:"TotalCount"`
	PageNumber int                `json:"PageNumber"`
	PageSize   int                `json:"PageSize"`
}
