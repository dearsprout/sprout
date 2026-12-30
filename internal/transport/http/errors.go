package http

import (
	"net/http"

	usercontextdata "github.com/dearsprout/sprout/internal/features/usercontext/contract"
)

type HTTPError struct {
	Error       string                    `json:"error"`
	Code        string                    `json:"code"`
	UploadIDs   []string                  `json:"uploadIds,omitempty"`
	LocalSpeech *SpeechProgress           `json:"localSpeech,omitempty"`
	Current     *usercontextdata.TimeZone `json:"current,omitempty"`
}

var statusCodes = map[int]string{
	400: "invalid_params", 401: "unauthorized", 403: "forbidden", 404: "not_found", 405: "method_not_allowed",
	408: "timeout", 409: "conflict", 410: "gone", 412: "precondition_failed", 413: "too_large", 415: "unsupported_format", 416: "invalid_range",
	422: "unprocessable", 426: "upgrade_required", 429: "rate_limited", 500: "internal_error", 502: "provider_failed", 503: "unavailable", 504: "timeout",
}

var errorMessages = map[string]string{
	"invalid_params":                      "请求参数无效，请检查后重试。",
	"unauthorized":                        "请先登录或重新验证身份。",
	"forbidden":                           "没有权限执行此操作。",
	"not_found":                           "没有找到请求的内容。",
	"method_not_allowed":                  "该接口不支持此请求方法。",
	"timeout":                             "请求超时，请稍后重试。",
	"conflict":                            "当前状态与请求冲突，请刷新后重试。",
	"gone":                                "请求的内容已失效。",
	"precondition_failed":                 "请求条件不满足，请刷新后重试。",
	"too_large":                           "内容超过大小限制。",
	"unsupported_format":                  "不支持这种内容格式。",
	"invalid_range":                       "请求的字节范围无效。",
	"unprocessable":                       "无法处理提交的内容。",
	"upgrade_required":                    "此接口需要建立 WebSocket 连接。",
	"rate_limited":                        "请求过于频繁，请稍后重试。",
	"internal_error":                      "操作未完成，请稍后重试。",
	"provider_failed":                     "上游服务处理失败，请稍后重试。",
	"unavailable":                         "服务暂不可用，请稍后重试。",
	"invalid_query":                       "请检查查询参数。",
	"invalid_cursor":                      "翻页位置无效，请重新加载列表。",
	"revision_required":                   "请提供当前版本号。",
	"revision_conflict":                   "版本已变化，请刷新后重试。",
	"invalid_reset_epoch":                 "重置序号超出当前范围，请重新连接。",
	"reset_failed":                        "重置失败，请检查服务状态。",
	"reset_in_progress":                   "助理正在重置，请稍后再试。",
	"stream_unavailable":                  "连接已中断，请重新连接。",
	"activity_refresh_required":           "活动记录已变化，请重新加载。",
	"session_dependency":                  "请先处理会话关联的内容。",
	"session_busy":                        "会话正在使用中，请稍后再试。",
	"primary_protected":                   "主聊不支持此操作。",
	"session_unavailable":                 "会话不可用，请重新打开。",
	"sticker_not_found":                   "找不到这张表情。",
	"reply_source_not_found":              "找不到要引用的消息或附件。",
	"goal_reference_not_found":            "找不到要引用的目标。",
	"artifact_file_missing":               "产物文件已丢失。",
	"upload_not_found":                    "部分附件不存在，请重新上传。",
	"already_exists":                      "目标已存在或已被修改。",
	"document_changed":                    "文档已变化，请重新打开后再保存。",
	"unknown_asset":                       "找不到对应的头像资源。",
	"not_ready":                           "头像资源尚未准备好。",
	"connector_permissions_unavailable":   "暂时无法读取连接器权限。",
	"approval_required":                   "此操作需要先获得批准。",
	"outcome_unknown":                     "操作结果未确认，请先核实当前状态，避免重复执行。",
	"credential_rejected":                 "连接资料无效，请检查后重试。",
	"provider_unreachable":                "无法连接服务，请稍后重试。",
	"account_in_use":                      "此账号仍在使用中。",
	"invalid_key":                         "密钥无效，请检查后重试。",
	"model_unavailable":                   "模型尚未配置或暂不可用。",
	"model_not_found":                     "找不到指定的模型。",
	"not_installed":                       "运行时尚未安装。",
	"not_logged_in":                       "请先登录运行时。",
	"probe_timeout":                       "检查运行时超时，请稍后重试。",
	"probe_failed":                        "无法确认运行时状态。",
	"thinking_unsupported":                "该模型不支持所选思考设置。",
	"thinking_unknown":                    "暂时无法确认模型的思考能力。",
	"builtin_unavailable":                 "内置运行时暂不可用。",
	"local_speech_in_use":                 "本机听写正在使用中。",
	"local_speech_preparing":              "本机听写正在准备。",
	"local_speech_failed":                 "本机听写准备失败。",
	"local_speech_unsupported":            "当前设备不支持本机听写。",
	"feed_generation_paused":              "动态生成已暂停。",
	"app_action_timeout":                  "应用操作超时。",
	"app_public_search_permission_denied": "尚未允许应用公开搜索。",
	"app_task_forbidden":                  "没有权限运行此应用任务。",
	"app_capability_forbidden":            "没有权限使用此应用能力。",
	"publication_changed":                 "应用版本已变化，请重新打开。",
	"app_state_changed":                   "应用状态已变化，请刷新后重试。",
	"action_call_id_conflict":             "此操作标识已用于其他请求。",
	"app_operation_not_found":             "找不到此应用操作。",
	"app_runtime_busy":                    "应用正忙，请稍后再试。",
	"app_operation_failed":                "应用操作失败，请稍后重试。",
	"invalid_audio":                       "音频格式无效。",
	"audio_limit":                         "录音超过长度限制。",
	"transcription_timeout":               "听写超时，请重试。",
	"provider_unavailable":                "语音服务暂不可用。",
	"browser_active":                      "请先关闭正在使用的浏览器窗口。",
	"browser_unavailable":                 "浏览器暂不可用。",
	"invalid_message":                     "消息格式无效。",
	"invalid_action":                      "操作参数无效。",
	"lease_unavailable":                   "当前无法取得控制权。",
	"blocked":                             "目标或操作已被拦截。",
	"busy":                                "当前正在处理其他操作，请稍后再试。",
	"capacity":                            "并发数量已达上限，请稍后再试。",
	"device_offline":                      "所选设备已离线。",
	"device_unavailable":                  "所选设备暂不可用。",
	"unsupported":                         "不支持此操作。",
	"rejected":                            "设备拒绝了本次操作。",
	"navigation_requires_authorization":   "前往该页面需要授权。",
	"condition_not_met":                   "页面尚未满足操作条件。",
	"covered":                             "目标被遮挡。",
	"not_visible":                         "目标不可见。",
	"disabled":                            "目标已停用。",
	"not_editable":                        "目标不可编辑。",
	"moving":                              "目标仍在移动。",
	"ambiguous":                           "无法确定唯一目标。",
	"page_load_failed":                    "页面加载失败。",
	"destination_address_blocked":         "目标地址已被拦截。",
	"dns_unavailable":                     "域名解析暂不可用。",
	"proxy_unavailable":                   "网络代理暂不可用。",
	"duplicate_input":                     "此输入已处理，请勿重复提交。",
	"stale_reference":                     "页面已变化，请刷新后重试。",
	"stale_focus":                         "输入焦点已变化，请重新选择。",
	"stale_gesture":                       "手势已失效，请重新操作。",
	"gesture_active":                      "请先结束当前手势。",
	"wrong_controller":                    "浏览器正由其他人控制。",
	"history_unavailable":                 "该方向没有浏览历史。",
	"window_ended":                        "浏览器窗口已关闭。",
	"network_unavailable":                 "暂时无法验证网络连接。",
	"preview_unavailable":                 "浏览器预览暂不可用。",
	"device_preview_unavailable":          "请在对应设备上查看页面。",
	"interrupted":                         "操作已中断。",
	"action_failed":                       "操作失败，请查看当前页面。",
	"idle_timeout":                        "手势已因长时间未操作而取消。",
}

func errorText(code string) string {
	if v := errorMessages[code]; v != "" {
		return v
	}
	return errorMessages["internal_error"]
}

func writeError(w http.ResponseWriter, status int, message string) {
	code := statusCodes[status]
	if code == "" {
		code = "internal_error"
	}
	if _, known := errorMessages[message]; known {
		code = message
		message = errorText(code)
	}
	if message == "" {
		message = errorText(code)
	}
	writeJSON(w, status, HTTPError{Code: code, Error: message})
}

func RuntimeUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "unavailable")
}

// The standard mux, range handling and WebSocket upgrade helpers can emit
// plain-text errors. Preserve their protocol headers and suppress only that body.
type apiWriter struct {
	http.ResponseWriter
	replaced bool
}

func (w *apiWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *apiWriter) WriteHeader(status int) {
	h := w.Header()
	if status < 400 || h.Get("Content-Type") == "application/json; charset=utf-8" {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.replaced = true
	h.Del("Content-Length")
	h.Del("Content-Disposition")
	h.Del("Content-Encoding")
	h.Set("Cache-Control", "no-store")
	writeError(w.ResponseWriter, status, statusCodes[status])
}
func (w *apiWriter) Write(p []byte) (int, error) {
	if w.replaced {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}
