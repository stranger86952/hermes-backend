// File: internal/handler/agent_handler.go
package handler

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/service"
)

type AgentHandler struct {
	agentService *service.AgentService
}

func NewAgentHandler(agentService *service.AgentService) *AgentHandler {
	return &AgentHandler{agentService: agentService}
}

func (h *AgentHandler) ListTasks(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	res, err := h.agentService.ListTasks(r.Context(), userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *AgentHandler) CreateTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.CreateAgentTaskRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	task, err := h.agentService.CreateTask(r.Context(), userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusCreated, task)
}

func (h *AgentHandler) UpdateTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	var req model.UpdateAgentTaskRequest
	if err := decodeJSONBody(r, &req); err != nil {
		middleware.WriteAppError(w, err)
		return
	}

	taskID := chi.URLParam(r, "taskId")
	task, err := h.agentService.UpdateTask(r.Context(), taskID, userID, req)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, task)
}

func (h *AgentHandler) DeleteTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	taskID := chi.URLParam(r, "taskId")
	if err := h.agentService.DeleteTask(r.Context(), taskID, userID); err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AgentHandler) ListLogs(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	taskID := chi.URLParam(r, "taskId")
	res, err := h.agentService.ListLogs(r.Context(), taskID, userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}

func (h *AgentHandler) RunTask(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "認証が必要です。", nil)
		return
	}

	taskID := chi.URLParam(r, "taskId")
	logEntry, err := h.agentService.RunTaskByUser(r.Context(), taskID, userID)
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, logEntry)
}

// Tick は POST /api/v1/internal/agents/tick を処理する（X-Scheduler-Secret で SCHEDULER_SECRET を検証）。
func (h *AgentHandler) Tick(w http.ResponseWriter, r *http.Request) {
	expectedSecret := strings.TrimSpace(os.Getenv("SCHEDULER_SECRET"))
	if expectedSecret == "" {
		middleware.WriteError(w, http.StatusServiceUnavailable, model.ErrCodeInternalServerError, "SCHEDULER_SECRET が設定されていません。", nil)
		return
	}
	provided := strings.TrimSpace(r.Header.Get("X-Scheduler-Secret"))
	if subtle.ConstantTimeCompare([]byte(provided), []byte(expectedSecret)) != 1 {
		middleware.WriteError(w, http.StatusUnauthorized, model.ErrCodeUnauthorized, "X-Scheduler-Secret が不正です。", nil)
		return
	}

	res, err := h.agentService.ExecuteDueTasks(r.Context())
	if err != nil {
		middleware.WriteAppError(w, err)
		return
	}
	middleware.WriteJSON(w, http.StatusOK, res)
}