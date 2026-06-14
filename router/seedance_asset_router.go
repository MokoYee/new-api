package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func SetSeedanceAssetRouter(router *gin.Engine) {
	assetRouter := router.Group("/v1/seedance/assets")
	assetRouter.Use(middleware.RouteTag("relay"))
	assetRouter.Use(middleware.SystemPerformanceCheck())
	assetRouter.Use(middleware.TokenAuth())
	{
		assetRouter.POST("/sync", controller.SeedanceAssetUploadSync)
		assetRouter.POST("/async", controller.SeedanceAssetUploadAsync)
		assetRouter.GET("/tasks/:task_id", controller.SeedanceAssetTask)
	}
}
