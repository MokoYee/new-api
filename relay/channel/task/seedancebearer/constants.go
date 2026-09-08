package seedancebearer

const ChannelName = "seedance"

var ModelList = []string{
	"doubao-seedance-2-0-260128",
	"doubao-seedance-2-0-mini-260615",
	"doubao-seedance-2-0-fast-260128",
	"doubao-seedance-2-5-260628",
	"minimax-h3",
}

const (
	submitPath          = "/api/v3/contents/generations/tasks"
	fetchPath           = "/api/v3/contents/generations/tasks/%s"
	maxTaskResponseSize = 8 << 20
	maxDurationSeconds  = 30
)
