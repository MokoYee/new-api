package eclouddance

const ChannelName = "ecloud-dance"

var ModelList = []string{}

const (
	mappingPath         = "/mapping/query"
	submitPath          = "/contents/generations/tasks"
	fetchPath           = "/contents/generations/tasks/%s"
	maxTaskRequestSize  = 8 << 20
	maxTaskResponseSize = 8 << 20
)
