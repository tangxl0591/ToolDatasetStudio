// Package api 提供 REST API 与前端静态页面服务。
// 统一响应格式：{"data": ..., "error": null}；
// 出错时 error 含稳定错误码、中文消息与可选的字段级 details。
package api

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"tooldatasetstudio/internal/validation"
)

// 稳定错误码。
const (
	CodeValidation = "VALIDATION_ERROR"
	CodeBadRequest = "BAD_REQUEST"
	CodeNotFound   = "NOT_FOUND"
	CodeConflict   = "CONFLICT"
	CodeInternal   = "INTERNAL_ERROR"
)

type apiError struct {
	Code    string                  `json:"code"`
	Message string                  `json:"message"`
	Details []validation.FieldError `json:"details,omitempty"`
}

type envelope struct {
	Data  any       `json:"data"`
	Error *apiError `json:"error"`
}

func ok(c *gin.Context, status int, data any) {
	c.JSON(status, envelope{Data: data, Error: nil})
}

func fail(c *gin.Context, status int, code, message string, details []validation.FieldError) {
	c.JSON(status, envelope{
		Data:  nil,
		Error: &apiError{Code: code, Message: message, Details: details},
	})
}

func failValidation(c *gin.Context, details []validation.FieldError) {
	msg := "输入校验失败"
	if len(details) > 0 {
		msg = details[0].Message
	}
	fail(c, http.StatusBadRequest, CodeValidation, msg, details)
}

func failNotFound(c *gin.Context, what string) {
	fail(c, http.StatusNotFound, CodeNotFound, what+"不存在", nil)
}

func failInternal(c *gin.Context, err error) {
	// 内部错误细节只进日志，不回给前端。
	c.Error(err) //nolint:errcheck
	fail(c, http.StatusInternalServerError, CodeInternal, "服务器内部错误，请查看服务日志", nil)
}

// pagination 解析 page / page_size 查询参数。
type pagination struct {
	Page     int
	PageSize int
}

func parsePagination(c *gin.Context) pagination {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	return pagination{Page: page, PageSize: size}
}

func (p pagination) offset() int { return (p.Page - 1) * p.PageSize }

// listData 是列表接口的 data 结构。
type listData struct {
	Items    any   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
}

// parseID 解析路径中的数字 ID，失败返回 false。
func parseID(c *gin.Context, param string) (uint, bool) {
	n, err := strconv.ParseUint(c.Param(param), 10, 64)
	if err != nil || n == 0 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "ID 不合法: "+c.Param(param), nil)
		return 0, false
	}
	return uint(n), true
}
