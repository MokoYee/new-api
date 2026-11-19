package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

func SetVideoRouter(router *gin.Engine) {
	visualValidationCallbackRouter := router.Group("/api/v3")
	visualValidationCallbackRouter.Use(middleware.RouteTag("relay"))
	{
		visualValidationCallbackRouter.GET("/visual-validation/callback", controller.VideoVisualValidationCallback)
	}

	videoTaskCallbackRouter := router.Group("/ark/api/v3")
	videoTaskCallbackRouter.Use(middleware.RouteTag("relay"))
	videoTaskCallbackRouter.Use(middleware.AnonymousRequestBodyLimit())
	{
		videoTaskCallbackRouter.POST("/contents/generations/tasks/callback", controller.VideoTaskCallback)
	}

	// Video proxy: accepts either session auth (dashboard) or token auth (API clients)
	videoProxyRouter := router.Group("/v1")
	videoProxyRouter.Use(middleware.RouteTag("relay"))
	videoProxyRouter.Use(middleware.VideoProxyLog("artifact"))
	videoProxyRouter.Use(middleware.TokenOrUserAuth())
	{
		videoProxyRouter.GET("/videos/:task_id/content", controller.VideoProxy)
	}

	videoV1Router := router.Group("/v1")
	videoV1Router.Use(middleware.RouteTag("relay"))
	videoV1Router.Use(middleware.VideoProxyLog("task"))
	videoV1Router.Use(middleware.TokenAuth(), middleware.Distribute())
	{
		// Legacy read compatibility: keep the historical response envelope while
		// reusing the local task lookup in RelayTaskFetch. The old POST creation
		// endpoint remains retired.
		videoV1Router.GET("/video/generations/:task_id", controller.RelayTaskFetch)
		videoV1Router.POST("/videos/:video_id/remix", controller.RelayTask)
	}
	// openai compatible API video routes
	// docs: https://platform.openai.com/docs/api-reference/videos/create
	{
		videoV1Router.POST("/videos", controller.RelayTask)
		videoV1Router.GET("/videos/:task_id", defaultPluginDispatcher.handOffNativeTaskQuery, controller.RelayTaskFetch)
	}

	turboVideoRouter := router.Group("/api/v3")
	turboVideoRouter.Use(middleware.RouteTag("relay"))
	turboVideoRouter.Use(middleware.SystemPerformanceCheck())
	turboVideoRouter.Use(middleware.VideoProxyLog("task"))
	turboVideoRouter.Use(defaultPluginDispatcher.dispatch, middleware.TokenAuth(), middleware.Distribute())
	{
		turboVideoRouter.POST("/contents/generations/tasks", controller.RelayTask)
		turboVideoRouter.GET("/contents/generations/tasks/:task_id", controller.RelayTaskFetch)
	}

	volcArkVideoRouter := router.Group("/ark/api/v3")
	volcArkVideoRouter.Use(middleware.RouteTag("relay"))
	volcArkVideoRouter.Use(middleware.VideoProxyLog("task"))
	volcArkVideoRouter.Use(middleware.SystemPerformanceCheck())
	volcArkVideoRouter.Use(middleware.TokenAuth(), middleware.Distribute())
	// 系统鉴权、分组和选路错误优先返回平台协议，只有通过前置检查才进入 Ark 业务协议。
	volcArkVideoRouter.Use(middleware.VolcArkTaskContract())
	{
		volcArkVideoRouter.POST("/contents/generations/tasks", controller.RelayTask)
		volcArkVideoRouter.GET("/contents/generations/tasks/:task_id", controller.RelayTaskFetch)
	}

	volcArkVideoDeleteRouter := router.Group("/ark/api/v3")
	volcArkVideoDeleteRouter.Use(middleware.RouteTag("relay"))
	volcArkVideoDeleteRouter.Use(middleware.VideoProxyLog("task"))
	volcArkVideoDeleteRouter.Use(middleware.SystemPerformanceCheck())
	volcArkVideoDeleteRouter.Use(middleware.TokenAuth())
	volcArkVideoDeleteRouter.Use(middleware.VolcArkTaskContract())
	{
		volcArkVideoDeleteRouter.DELETE("/contents/generations/tasks/:task_id", controller.DeleteVolcArkVideoTask)
	}

	turboVideoMaterialRouter := router.Group("/api/v3")
	turboVideoMaterialRouter.Use(middleware.RouteTag("relay"))
	turboVideoMaterialRouter.Use(middleware.SystemPerformanceCheck())
	turboVideoMaterialRouter.Use(middleware.VideoMaterialAuthDispatch())
	turboVideoMaterialRouter.Use(middleware.UnifiedVideoMaterialOperationLog())
	turboVideoMaterialRouter.Use(middleware.VideoMaterialAccess())
	{
		turboVideoMaterialRouter.POST("", controller.ProxyVideoMaterialVolcArk)
		turboVideoMaterialRouter.POST("/", controller.ProxyVideoMaterialVolcArk)
	}

	videoAssetRouter := router.Group("/v1/video/assets")
	videoAssetRouter.Use(middleware.RouteTag("relay"))
	videoAssetRouter.Use(middleware.VideoProxyLog("asset"))
	videoAssetRouter.Use(middleware.TokenAuth())
	videoAssetRouter.Use(middleware.VideoMaterialAccess())
	{
		videoAssetRouter.POST("", controller.CreateVideoAsset)
		videoAssetRouter.GET("/:asset_id", controller.GetVideoAsset)
	}

	videoMaterialRouter := router.Group("/api/v1")
	videoMaterialRouter.Use(middleware.RouteTag("relay"))
	videoMaterialRouter.Use(middleware.SystemPerformanceCheck())
	videoMaterialRouter.Use(middleware.TokenAuth(), middleware.TurboCompatibleVideoMaterialOperationLog())
	videoMaterialRouter.Use(middleware.VideoMaterialAccess())
	{
		videoMaterialRouter.POST("/groups", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.GET("/groups", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.GET("/groups/:id", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.PUT("/groups/:id", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.DELETE("/groups/:id", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.POST("/assets", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.GET("/assets", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.POST("/assets/:id/recreate", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.GET("/assets/:id", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.PUT("/assets/:id", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.DELETE("/assets/:id", controller.RetiredTurboVideoMaterialEndpoint)
		videoMaterialRouter.GET("/auth/me", controller.ProxyVideoMaterialAuthMe)
		videoMaterialRouter.POST("/credentials", controller.ProxyVideoMaterialCredentials)
		videoMaterialRouter.POST("/avatars/sessions", controller.ProxyVideoMaterialAvatarSessions)
		videoMaterialRouter.GET("/avatars/sessions/:byted_token/result", controller.ProxyVideoMaterialAvatarSessionResult)
		videoMaterialRouter.GET("/avatars/sessions/:byted_token/status", controller.ProxyVideoMaterialAvatarSessionStatus)
	}

	klingV1Router := router.Group("/kling/v1")
	klingV1Router.Use(middleware.RouteTag("relay"))
	klingV1Router.Use(middleware.VideoProxyLog("task"))
	klingV1Router.Use(defaultPluginDispatcher.dispatch, middleware.KlingRequestConvert(), middleware.TokenAuth(), middleware.Distribute())
	{
		klingV1Router.POST("/videos/text2video", controller.RelayTask)
		klingV1Router.POST("/videos/image2video", controller.RelayTask)
		klingV1Router.GET("/videos/text2video/:task_id", controller.RelayTaskFetch)
		klingV1Router.GET("/videos/image2video/:task_id", controller.RelayTaskFetch)
	}

	// Jimeng official API routes - direct mapping to official API format
	jimengOfficialGroup := router.Group("jimeng")
	jimengOfficialGroup.Use(middleware.RouteTag("relay"))
	jimengOfficialGroup.Use(middleware.VideoProxyLog("task"))
	jimengOfficialGroup.Use(middleware.JimengRequestConvert(), middleware.TokenAuth(), middleware.Distribute())
	{
		// Maps to: /?Action=CVSync2AsyncSubmitTask&Version=2022-08-31 and /?Action=CVSync2AsyncGetResult&Version=2022-08-31
		jimengOfficialGroup.POST("/", controller.RelayTask)
	}
}
