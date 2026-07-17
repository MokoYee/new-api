package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func SetVVDanceAssetRouter(router *gin.Engine) {
	assetRouter := router.Group("/api/open/v1/local-assets")
	assetRouter.Use(middleware.RouteTag("relay"))
	assetRouter.Use(middleware.SystemPerformanceCheck())
	assetRouter.Use(middleware.TokenAuth())
	{
		assetRouter.POST("", controller.CreateVVDanceAsset)
		assetRouter.GET("", controller.ListVVDanceAssets)
		assetRouter.DELETE("", controller.DeleteVVDanceAssets)
	}
}
