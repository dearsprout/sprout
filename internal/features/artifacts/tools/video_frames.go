package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	workspacefs "github.com/dearsprout/sprout/internal/capabilities/sandbox/files"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type videoStore interface {
	ArtifactStream(context.Context, string, string) (artifactsdata.StreamMetadata, error)
	VideoContent(context.Context, string, string) ([]byte, error)
}

type frameKey struct {
	session, work, id, etag string
	second                  float64
}
type cachedFrame struct {
	image media.ModelImage
	at    time.Time
}

// VideoFrames belongs to one registry. Check live session ownership and deletion
// before cache lookup. Never retain the MP4, or share pixels between runs.
type VideoFrames struct {
	Decode func(context.Context, []byte, []float64) ([][]byte, error)
	mu     sync.Mutex
	cache  map[frameKey]cachedFrame
	bytes  int
}

func (v *VideoFrames) remember(key frameKey, img media.ModelImage) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.cache == nil {
		v.cache = make(map[frameKey]cachedFrame)
	}
	if _, exists := v.cache[key]; exists {
		return
	}
	for len(v.cache) >= 32 || v.bytes+img.Bytes > 8<<20 {
		var oldest frameKey
		var stamp time.Time
		for k, f := range v.cache {
			if stamp.IsZero() || f.at.Before(stamp) {
				oldest, stamp = k, f.at
			}
		}
		v.bytes -= v.cache[oldest].image.Bytes
		delete(v.cache, oldest)
	}
	img.Data = slices.Clone(img.Data)
	v.cache[key] = cachedFrame{img, time.Now()}
	v.bytes += img.Bytes
}

// Each returned index corresponds to the same input second, including failures.
func (r *Tools) frames(ctx context.Context, w workdata.Work, video artifactsdata.StreamMetadata, times []float64) ([]media.ModelImage, error) {
	v := r.VideoFrames
	store, ok := r.Store.(videoStore)
	if !ok || v == nil || v.Decode == nil || video.Status != artifactsdata.ArtifactReady {
		return nil, workspacefs.ErrUnavailable
	}
	images := make([]media.ModelImage, len(times))
	var missing []float64
	key := frameKey{session: w.SessionID, work: w.ID, id: video.ID, etag: video.ETag}
	v.mu.Lock()
	for i, s := range times {
		key.second = s
		if cached, ok := v.cache[key]; ok {
			images[i] = cached.image
		} else {
			missing = append(missing, s)
		}
	}
	v.mu.Unlock()
	if len(missing) == 0 {
		return images, nil
	}
	if status, ok := r.Store.(interface{ AnalyzingVideo(workdata.Work) func() }); ok {
		defer status.AnalyzingVideo(w)()
	}
	data, err := store.VideoContent(ctx, w.SessionID, video.ID)
	if err != nil {
		return nil, err
	}
	raw, err := v.Decode(ctx, data, missing)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(raw) != len(missing) {
		return images, nil
	}
	for i, s := range times {
		if images[i].Bytes > 0 {
			continue
		}
		frame := raw[0]
		raw = raw[1:]
		if len(frame) == 0 || len(frame) > media.MaxThumbnailBytes {
			continue
		}
		img, _, err := media.PrepareModelImage(frame)
		if err != nil {
			continue
		}
		img.Source = "video"
		images[i] = img
		key.second = s
		v.remember(key, img)
	}
	return images, nil
}

func sampleCount(seconds float64) int {
	if seconds < 1 {
		return 1
	}
	return min(media.MaxContextImages, 1+int(math.Ceil(seconds/2)))
}

func evenlySpaced(start, end float64, n int) []float64 {
	var result []float64
	for i := range n {
		at := start
		if i > 0 {
			at = end
			if i < n-1 {
				at = min(end, max(start, math.Round((start+(end-start)*float64(i)/float64(n-1))*1e6)/1e6))
			}
		}
		result = append(result, at)
	}
	return result
}

func commentTimes(w workdata.Work, id string) []float64 {
	if reply := w.ReplyTo.Image(); reply != nil && reply.ArtifactID == id {
		return reply.Times
	}
	return nil
}

func uniqueTimes(times []float64) []float64 {
	var out []float64
	for _, s := range times {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// Prioritize annotations in submission order. Allocate a first image to each
// remaining attachment, then share extra slots round-robin across the videos.
func videoSlots(w workdata.Work, refs []media.Attachment, budget int) map[string]int {
	slots := make(map[string]int)
	wants := make(map[string]int)
	for _, ref := range refs {
		if ref.MediaType != artifactsdata.VideoMediaType || ref.Status != artifactsdata.ArtifactReady {
			continue
		}
		n := sampleCount(float64(ref.DurationMS) / 1000)
		if marked := uniqueTimes(commentTimes(w, ref.ID)); len(marked) > 0 {
			slots[ref.ID] = min(budget, len(marked))
			budget -= slots[ref.ID]
			n = len(marked)
		}
		wants[ref.ID] = n
	}
	for _, ref := range refs {
		if strings.HasPrefix(ref.MediaType, "image/") && ref.Status == artifactsdata.ArtifactReady {
			budget--
		}
	}
	for budget > 0 {
		before := budget
		for _, ref := range refs {
			if budget > 0 && slots[ref.ID] < wants[ref.ID] {
				slots[ref.ID]++
				budget--
			}
		}
		if before == budget {
			break
		}
	}
	return slots
}

func sampleTimes(duration float64, comments []float64, n int) []float64 {
	if n <= 0 {
		return nil
	}
	// Stay just inside the last frame for automatic sampling. Explicit times
	// (including the endpoint) are passed through untouched.
	end := math.Round((duration-min(.1, duration/20))*1e6) / 1e6
	if len(comments) == 0 {
		return evenlySpaced(0, end, n)
	}
	times := uniqueTimes(comments)
	times = times[:min(n, len(times))]
	slices.Sort(times)
	return times
}

func frameLabel(i int, second float64, comments []float64) string {
	label := fmt.Sprintf("第 %d 张 %s 秒", i, strconv.FormatFloat(second, 'g', -1, 64))
	for j, s := range comments {
		if s == second {
			label += fmt.Sprintf("（第 %d 条评论）", j+1)
		}
	}
	return label
}

func videoLabel(ref media.Attachment) string {
	return fmt.Sprintf("视频 %q，%s，读取路径 artifact:%s", ref.Name, artifactsdata.VideoDurationLabel(ref.DurationMS), ref.ID)
}

func (r *Tools) attachVideo(ctx context.Context, w workdata.Work, ref media.Attachment, n int, budget *imageBudget, images *[]media.ModelImage) string {
	label := videoLabel(ref)
	if !w.AcceptsImages(r.ModelImageInput) {
		return "[" + label + "，当前模型无法查看画面或收听声音]"
	}
	if n == 0 || budget.count == 0 {
		return "[" + label + "，本次未附画面]"
	}
	store, ok := r.Store.(videoStore)
	if !ok {
		return "[" + label + "，无法读取画面]"
	}
	video, err := store.ArtifactStream(ctx, w.SessionID, ref.ID)
	if err != nil || video.MediaType != artifactsdata.VideoMediaType || video.Status != artifactsdata.ArtifactReady {
		return "[" + label + "，无法读取画面]"
	}
	comments := commentTimes(w, ref.ID)
	times := sampleTimes(float64(video.DurationMS)/1000, comments, min(n, budget.count))
	frames, err := r.frames(ctx, w, video, times)
	if err != nil {
		return "[" + label + "，无法读取画面]"
	}
	var labels []string
	for i, img := range frames {
		if !budget.fits(img.Bytes) {
			continue
		}
		*images = append(*images, img)
		budget.consume(img.Bytes)
		labels = append(labels, frameLabel(len(*images), times[i], comments))
	}
	if len(labels) == 0 {
		return "[" + label + "，取帧失败，无法查看画面或收听声音]"
	}
	if len(labels) < len(times) || len(uniqueTimes(comments)) > len(times) {
		labels = append(labels, "仅提供列出的画面，其他时间点未附图")
	}
	return "[" + label + "，无声音。" + strings.Join(labels, "，") + "]"
}

func (r *Tools) readVideo(ctx context.Context, w workdata.Work, video artifactsdata.StreamMetadata, times, span []float64) (workspacefs.ModelRead, error) {
	var result workspacefs.ModelRead
	if video.Status != artifactsdata.ArtifactReady {
		return result, fs.ErrNotExist
	}
	if !w.AcceptsImages(r.ModelImageInput) {
		return result, rttool.InputError("当前模型无法查看视频画面")
	}
	duration := float64(video.DurationMS) / 1000
	if (times != nil && (len(times) == 0 || len(times) > media.MaxContextImages)) ||
		(span != nil && (times != nil || len(span) != 2 || span[1] <= span[0])) {
		return result, rttool.InputError("请提供 1 至 8 个时间点，或一段起止时间")
	}
	for _, s := range slices.Concat(times, span) {
		if !(s >= 0 && s <= 7200) || (duration > 0 && s > duration) {
			return result, rttool.InputError("视频时间越界")
		}
	}
	switch {
	case span != nil:
		times = evenlySpaced(span[0], span[1], max(2, sampleCount(span[1]-span[0])))
	case times != nil:
		times = uniqueTimes(times)
		slices.Sort(times)
	default:
		times = sampleTimes(duration, nil, sampleCount(duration))
	}
	frames, err := r.frames(ctx, w, video, times)
	if errors.Is(err, recorderr.ErrNotFound) {
		return result, fs.ErrNotExist
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	var labels []string
	for i, img := range frames {
		if img.Bytes == 0 {
			continue
		}
		ref, err := r.WorkspaceFiles.SaveModelImage(ctx, w.SessionID, img)
		if err != nil {
			return workspacefs.ModelRead{}, err
		}
		result.Images = append(result.Images, ref)
		labels = append(labels, frameLabel(len(labels)+1, times[i], nil))
	}
	if len(labels) == 0 {
		return result, rttool.InputError("无法读取视频画面，未提供声音")
	}
	if len(labels) < len(times) {
		labels = append(labels, "其他时间点取帧失败")
	}
	result.Text = videoLabel(video.Artifact) + "，无声音。" + strings.Join(labels, "，")
	return result, nil
}
