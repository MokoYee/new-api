package k23seedance

const ChannelName = "k23-seedance"

var ModelList = []string{
	"doubao-seedance-2-0-260128",
	"doubao-seedance-2-0-mini-260615",
	"doubao-seedance-2-0-fast-260128",
	"doubao-seedance-2-5-260628",
}

const (
	submitPath                   = "/api/v3/contents/generations/tasks"
	fetchPath                    = "/api/v3/contents/generations/tasks/%s"
	maxTaskResponseSize          = 8 << 20
	minDurationSeconds           = 4
	maxSeedance20DurationSeconds = 15
	maxSeedance25DurationSeconds = 30
)
