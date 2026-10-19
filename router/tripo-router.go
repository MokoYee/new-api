package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/pkg/tripo"
	"github.com/gin-gonic/gin"
)

// SetTripoRouter 复用现有鉴权、分发和任务生命周期，保留 Tripo v3 公开路径。
func SetTripoRouter(router *gin.Engine) {
	submit := router.Group("/v3/generation")
	submit.Use(middleware.RouteTag("relay"), middleware.SystemPerformanceCheck(), middleware.TokenAuth(), middleware.TripoSubmissionGuard(), middleware.Distribute())
	for _, path := range []string{tripo.TextToModelPath, tripo.ImageToModelPath, tripo.MultiviewToModelPath, tripo.ImageToSplatPath} {
		submit.POST(path[len("/v3/generation"):], controller.RelayTask)
	}
	read := router.Group("/v3/tasks")
	read.Use(middleware.RouteTag("relay"), middleware.TokenAuth())
	read.GET("/:task_id", controller.GetTripoTask)
}
