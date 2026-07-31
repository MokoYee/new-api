package byteplusdance

const ChannelName = "byteplus-dance"

var ModelList = []string{}

const (
	submitPath          = "/contents/generations/tasks"
	fetchPath           = "/contents/generations/tasks/%s"
	maxTaskResponseSize = 8 << 20
)
