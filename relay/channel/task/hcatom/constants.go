package hcatom

const ChannelName = "hc-atom"

var ModelList = []string{}

const (
	submitPath          = "/v3/video/tasks"
	fetchPath           = "/v3/video/tasks/%s"
	maxTaskResponseSize = 8 << 20
)
