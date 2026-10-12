package controller

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// resolveVolcArkDraftTaskReferences 将统一视频请求中的平台任务 ID 替换为上游真实任务 ID。
//
// 当前版本只解决同一用户的任务 ID 映射，不改变渠道选择和重试策略。渠道绑定与跨渠道样片迁移
// 属于后续兼容能力，不能在这里隐式引入，否则会改变现有统一视频的选路行为。
func resolveVolcArkDraftTaskReferences(c *gin.Context) *taskdto.TaskError {
	if c == nil {
		return nil
	}
	tokenID := c.GetInt("token_id")
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "read_request_body_failed", http.StatusBadRequest)
	}
	body, err := storage.Bytes()
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "read_request_body_failed", http.StatusBadRequest)
	}

	var payload map[string]any
	if err := common.Unmarshal(body, &payload); err != nil {
		// 具体 JSON 结构由渠道适配器继续校验，避免在公共预处理层重复定义协议错误。
		return nil
	}
	content, ok := payload["content"].([]any)
	if !ok {
		return nil
	}

	resolved := make(map[string]string)
	rewritten := false
	for index, rawItem := range content {
		item, ok := rawItem.(map[string]any)
		if !ok || strings.TrimSpace(fmt.Sprint(item["type"])) != "draft_task" {
			continue
		}
		draft, ok := item["draft_task"].(map[string]any)
		if !ok {
			return invalidDraftTaskReference(index, "draft_task must be an object")
		}
		publicTaskID, ok := draft["id"].(string)
		publicTaskID = strings.TrimSpace(publicTaskID)
		if !ok || publicTaskID == "" {
			return invalidDraftTaskReference(index, "draft_task.id is required")
		}

		upstreamTaskID, found := resolved[publicTaskID]
		if !found {
			task, exists, lookupErr := model.GetByTaskId(c.GetInt("id"), publicTaskID)
			if lookupErr != nil {
				return service.TaskErrorWrapper(lookupErr, "get_draft_task_failed", http.StatusInternalServerError)
			}
			if !exists || task == nil || (tokenID > 0 && task.PrivateData.TokenId != tokenID) {
				return service.TaskErrorWrapperLocal(
					fmt.Errorf("draft task %s does not exist or is not owned by the current user token", publicTaskID),
					"draft_task_not_found",
					http.StatusBadRequest,
				)
			}
			upstreamTaskID = strings.TrimSpace(task.GetUpstreamTaskID())
			if upstreamTaskID == "" {
				return service.TaskErrorWrapperLocal(
					fmt.Errorf("draft task %s has no upstream task ID", publicTaskID),
					"draft_task_unavailable",
					http.StatusBadRequest,
				)
			}
			resolved[publicTaskID] = upstreamTaskID
		}
		if draft["id"] != upstreamTaskID {
			draft["id"] = upstreamTaskID
			rewritten = true
		}
	}
	if !rewritten {
		return nil
	}

	updatedBody, err := common.Marshal(payload)
	if err != nil {
		return service.TaskErrorWrapper(err, "marshal_request_body_failed", http.StatusInternalServerError)
	}
	if err := replaceVideoAssetRequestBody(c, updatedBody); err != nil {
		return service.TaskErrorWrapper(err, "replace_request_body_failed", http.StatusInternalServerError)
	}
	return nil
}

func invalidDraftTaskReference(index int, message string) *taskdto.TaskError {
	return service.TaskErrorWrapperLocal(fmt.Errorf("content[%d].%s", index, message), "invalid_request", http.StatusBadRequest)
}
