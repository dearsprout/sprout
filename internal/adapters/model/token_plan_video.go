package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

const tokenPlanVideo = "bailian-token-plan-video"

func videoError(err error) error {
	switch media.ImageGenerationError(err) {
	case media.ErrImageQuota:
		return media.ErrVideoQuota
	case media.ErrImageLimited:
		return media.ErrVideoLimited
	case media.ErrImageRejected:
		return media.ErrVideoRejected
	case media.ErrImageTimeout:
		return media.ErrVideoTimeout
	case media.ErrImageUnavailable:
		return media.ErrVideoUnavailable
	}
	return media.ErrVideoFailed
}

func videoInput(model string) string {
	switch model {
	case "happywan", "wan3.0-video":
		return media.VideoEnds
	case "happyhorse-1.1-i2v":
		return media.VideoFirst
	case "happyhorse-1.1-r2v":
		return media.VideoReference
	case "happyhorse-1.1-t2v":
		return media.VideoText
	}
	return ""
}

func (c *VideoClient) VideoProfile(context.Context) media.VideoProfile {
	if !c.Available() {
		return media.VideoProfile{}
	}
	p := media.VideoProfile{Model: c.config.Model, Mode: media.VideoText}
	if c.config.Protocol == tokenPlanVideo {
		p.Mode = videoInput(p.Model)
	}
	return p
}

func videoBody(model string, in media.VideoRequest) ([]byte, error) {
	n := len(in.References)
	if n > 2 {
		return nil, media.VideoError("最多提供两张图片")
	}
	if in.Duration == 0 {
		in.Duration = 5
	}
	if in.Duration < 2 || in.Duration > 15 {
		return nil, media.VideoError("视频时长须为 2 至 15 秒")
	}
	params := map[string]any{"duration": in.Duration, "resolution": "720P", "watermark": false}
	kinds := []string{"first_frame", "last_frame"}
	ratios := []string{"16:9", "9:16", "1:1", "3:4", "4:3", "21:9"}
	mode := videoInput(model)
	switch mode {
	case media.VideoEnds:
		ratios = append(ratios, "adaptive")
		if in.Ratio == "" && n > 0 {
			in.Ratio = "adaptive"
		}
	case media.VideoText, media.VideoFirst, media.VideoReference:
		if in.Duration < 3 {
			return nil, media.VideoError("HappyHorse 至少生成 3 秒视频")
		}
		ratios = append(ratios, "4:5", "5:4", "9:21")
		switch mode {
		case media.VideoText:
			if n != 0 {
				return nil, media.VideoError("当前文生视频模型不支持图片")
			}
		case media.VideoFirst:
			if n != 1 || in.Ratio != "" {
				return nil, media.VideoError("当前图生视频模型需要一张首帧图，画幅跟随图片，请省略 ratio")
			}
		case media.VideoReference:
			if n == 0 {
				return nil, media.VideoError("当前参考生视频模型需要一至两张参考图")
			}
			kinds = []string{"reference_image", "reference_image"}
		}
	default:
		return nil, media.ErrVideoUnavailable
	}
	if mode != media.VideoFirst {
		if in.Ratio == "" {
			in.Ratio = "16:9"
		}
		if !slices.Contains(ratios, in.Ratio) {
			return nil, media.VideoError("当前模型不支持这个画幅比例")
		}
		params["ratio"] = in.Ratio
	}
	input := map[string]any{"prompt": in.Prompt}
	if n > 0 {
		var images []map[string]string
		for i, ref := range in.References {
			images = append(images, map[string]string{"type": kinds[i], "url": "data:" + ref.MediaType + ";base64," + base64.StdEncoding.EncodeToString(ref.Data)})
		}
		input["media"] = images
	}
	return json.Marshal(map[string]any{"model": model, "input": input, "parameters": params})
}

type videoTask struct {
	ID     string `json:"task_id"`
	Status string `json:"task_status"`
	URL    string `json:"video_url"`
	Code   string `json:"code"`
}

var videoTaskID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,256}$")

func (c *VideoClient) requestTask(ctx context.Context, id string, body []byte) (videoTask, error) {
	var response struct {
		Code   string
		Output videoTask
	}
	u, err := url.Parse(c.config.Endpoint)
	if err != nil {
		return videoTask{}, media.ErrVideoUnavailable
	}
	method := http.MethodPost
	if id != "" {
		if !videoTaskID.MatchString(id) {
			return videoTask{}, media.ErrVideoFailed
		}
		method = http.MethodGet
		u.Path, u.RawPath, u.RawQuery = "/api/v1/tasks/"+id, "", ""
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return videoTask{}, media.ErrVideoUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	if id == "" {
		req.Header.Set("X-DashScope-Async", "enable")
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return videoTask{}, videoError(imageIOError(err))
	}
	defer resp.Body.Close()
	raw, err := readVideoProviderBody(resp.Body, 128<<10)
	if err != nil || json.Unmarshal(raw, &response) != nil || resp.StatusCode != 200 || response.Code != "" || response.Output.Code != "" {
		code := response.Code
		if quota.Failure(raw) {
			code = "insufficient_quota"
		}
		if code == "" {
			code = response.Output.Code
		}
		return videoTask{}, videoError(imageStatus(resp.StatusCode, code))
	}
	return response.Output, nil
}

func (c *VideoClient) asyncVideo(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
	var out media.GeneratedVideo
	ctx, cancel := context.WithTimeout(ctx, media.VideoTimeout)
	defer cancel()
	id := in.TaskID
	if id == "" {
		body, err := videoBody(c.config.Model, in)
		if err != nil {
			return out, err
		}
		if in.Submitted == nil {
			return out, media.ErrVideoUnavailable
		}
		task, err := c.requestTask(ctx, "", body)
		if err != nil {
			return out, err
		}
		if !videoTaskID.MatchString(task.ID) {
			return out, media.ErrVideoFailed
		}
		id = task.ID
		if err = in.Submitted(ctx, id); err != nil {
			return out, err
		}
	}
	for {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		task, err := c.requestTask(ctx, id, nil)
		if err != nil {
			return out, err
		}
		if task.ID != "" && task.ID != id {
			return out, media.ErrVideoFailed
		}
		switch task.Status {
		case "PENDING", "RUNNING":
			select {
			case <-ctx.Done():
				return out, ctx.Err()
			case <-time.After(c.pollInterval):
			}
		case "SUCCEEDED":
			body, _, err := c.config.download(ctx, task.URL, "video/mp4", "Sprout-Video/1.0", media.MaxVideoBytes, 90*time.Second, func(s string) bool { return s == "video/mp4" })
			if err != nil {
				var failed *media.ImageFailure
				if errors.As(err, &failed) && (failed.Kind == "size_limit" || failed.Kind == "unsupported_format") {
					return out, media.ErrVideoInvalid
				}
				return out, videoError(err)
			}
			if media.ValidateVideo(body) != nil {
				return out, media.ErrVideoInvalid
			}
			out.Content = body
			return out, nil
		case "FAILED", "CANCELED", "UNKNOWN":
			return out, media.ErrVideoFailed
		default:
			return out, media.ErrVideoFailed
		}
	}
}
