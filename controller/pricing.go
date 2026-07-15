package controller

import (
	"fmt"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func getModelCatalogVisitorGroups(c *gin.Context) (authenticated bool, userGroup string, usableGroups map[string]string, err error) {
	if rawUserID, exists := c.Get("id"); exists {
		authenticated = true
		userID, ok := rawUserID.(int)
		if !ok || userID <= 0 {
			return false, "", nil, fmt.Errorf("invalid authenticated user id")
		}

		user, getErr := model.GetUserCache(userID)
		if getErr != nil {
			return false, "", nil, fmt.Errorf("get authenticated user: %w", getErr)
		}
		if user.Status != common.UserStatusEnabled {
			return false, "", nil, fmt.Errorf("authenticated user is disabled")
		}
		userGroup = user.Group
	}

	// 与令牌创建接口保持同一组选项口径：普通组必须仍配置了倍率，auto 单独保留。
	rawUsableGroups := service.GetUserUsableGroups(userGroup)
	configuredRatios := ratio_setting.GetGroupRatioCopy()
	usableGroups = make(map[string]string, len(rawUsableGroups))
	for group, description := range rawUsableGroups {
		if group == "auto" {
			usableGroups[group] = description
			continue
		}
		if _, exists := configuredRatios[group]; exists {
			usableGroups[group] = description
		}
	}
	return authenticated, userGroup, usableGroups, nil
}

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroups map[string]string, exposeGroups bool) []model.Pricing {
	filtered := make([]model.Pricing, 0, len(pricing))
	if len(pricing) == 0 || len(usableGroups) == 0 {
		return filtered
	}

	allVisibleGroups := make([]string, 0, len(usableGroups))
	for group := range usableGroups {
		if group != "auto" {
			allVisibleGroups = append(allVisibleGroups, group)
		}
	}
	sort.Strings(allVisibleGroups)

	for _, item := range pricing {
		visibleGroups := make([]string, 0, len(item.EnableGroup))
		if common.StringsContains(item.EnableGroup, "all") {
			// all 是内部通配标记；对外展开为访问者实际可选的具体普通组。
			visibleGroups = append(visibleGroups, allVisibleGroups...)
		} else {
			seen := make(map[string]struct{}, len(item.EnableGroup))
			for _, group := range item.EnableGroup {
				if _, exists := usableGroups[group]; !exists {
					continue
				}
				if _, duplicated := seen[group]; duplicated {
					continue
				}
				seen[group] = struct{}{}
				visibleGroups = append(visibleGroups, group)
			}
		}
		if len(visibleGroups) == 0 {
			continue
		}

		// item 是值拷贝，visibleGroups 也是新切片，禁止污染全局 pricingMap 缓存。
		if exposeGroups {
			item.EnableGroup = visibleGroups
		} else {
			item.EnableGroup = []string{}
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func GetPricing(c *gin.Context) {
	authenticated, userGroup, usableGroups, err := getModelCatalogVisitorGroups(c)
	if err != nil {
		common.SysError("resolve model catalog visitor groups: " + err.Error())
		common.ApiErrorMsg(c, "获取模型广场可用分组失败")
		return
	}

	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroups, authenticated)
	groupRatio := map[string]float64{}
	responseUsableGroups := map[string]string{}
	autoGroups := []string{}
	if authenticated {
		configuredRatios := ratio_setting.GetGroupRatioCopy()
		for group := range usableGroups {
			ratio, exists := configuredRatios[group]
			if !exists {
				continue
			}
			if specialRatio, hasSpecialRatio := ratio_setting.GetGroupGroupRatio(userGroup, group); hasSpecialRatio {
				ratio = specialRatio
			}
			groupRatio[group] = ratio
		}
		responseUsableGroups = usableGroups
		for _, group := range service.GetUserAutoGroup(userGroup) {
			if _, exists := usableGroups[group]; exists {
				autoGroups = append(autoGroups, group)
			}
		}
	}

	c.JSON(200, gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            model.GetVendors(),
		"group_ratio":        groupRatio,
		"usable_group":       responseUsableGroups,
		"supported_endpoint": model.GetSupportedEndpointMap(),
		"auto_groups":        autoGroups,
		"pricing_version":    "a42d372ccf0b5dd13ecf71203521f9d2",
	})
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		c.JSON(200, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		c.JSON(200, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(200, gin.H{
		"success": true,
		"message": "重置模型倍率成功",
	})
}
