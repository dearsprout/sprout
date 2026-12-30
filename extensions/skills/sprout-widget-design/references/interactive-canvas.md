# 动画和立体画布指南

制作立体模型、粒子效果或包含大量运动元素的交互卡片时，用单个 `<canvas>` 绘制画面，再配合简洁的按钮和状态保存。用几十个 CSS 3D 节点、滤镜或独立动画层拼装场景，在移动设备上合成开销高，画面也容易显得扁平。

## 画布渲染

- **单画布绘制**：立体场景、粒子和大量运动物体集中在单个 `<canvas>` 中渲染，可选 WebGL 或 2D 透视投影按深度排序。使用 WebGL 时，上下文不可用或丢失时回退到 2D 投影或静态图。
- **分辨率控制**：按 `Math.min(window.devicePixelRatio || 1, 2)` 计算画布像素宽高，并监听 `ResizeObserver` 随容器宽度同步缩放，避免在窄屏溢出或在高倍屏浪费像素。
- **真实立体感**：立体感来自三维顶点几何、光照、遮挡（背面剔除或深度排序）和近大远小的透视投影，少用平面切片叠加冒充立体结构。
- **唯一动画循环**：整张卡片只维护一个 `requestAnimationFrame` 循环，按相邻帧的时间差推进状态，并把单步时长限制在合理上限（如 0.05 秒）防止切回页面时跳变。画面静止时停止循环，交互或开启自动播放后再启动。
- **克制 CSS 动效**：CSS 动画只用于少量元素，且只改 `transform` 和 `opacity`。避免对大面积区域同时做 `blur`、`backdrop-filter` 或多层发光阴影动画。
- **减少动态效果**：读取 `matchMedia("(prefers-reduced-motion: reduce)").matches`，偏好减少动效时默认暂停自动旋转或减弱动画幅度，同时保留完整首帧和手动操作。
- **离屏暂停由宿主接管**：卡片滚出屏幕时，宿主会自动暂停 `requestAnimationFrame` 和 CSS 动画，卡片脚本无需自行监听页面可见性。

## 手势操作

- **Pointer Events**：拖拽和点击统一监听 `pointerdown`、`pointermove`、`pointerup` 和 `pointercancel`，按下时对主指针调用 `setPointerCapture`，松手或取消时释放捕获并结束拖动状态。
- **用 `touch-action` 划分手势**：
  - 只需要横向旋转或横向拖动时，给画布设 `touch-action: pan-y`，让用户的上下滑动照常滚动聊天。
  - 需要全方向拖动或双指缩放时，给操作区设 `touch-action: none`，手指在上面滑动时聊天不滚动。操作区周围要留出能滚动聊天的空白或文字。
  - 宿主在触摸开始时根据元素的 `touch-action` 判断手势归属，不要依赖 `touchmove` 中的 `preventDefault`。
- **处理 `pointercancel`**：系统或宿主中断手势时会派发 `pointercancel`，必须清理拖动标志和指针捕获，避免画面卡死在拖动状态。
- **不要使用长按**：长按约半秒由宿主打开消息回复菜单，卡片内不要把长按用作交互触发。
- **提供可见按钮**：自动旋转、开关、模式切换和复位等常用动作做成看得见的按钮，触控目标至少 44 × 44 px。
- **滚轮归聊天**：鼠标滚轮始终滚动聊天，卡片收不到。桌面端缩放用按钮或触控板双指捏合（`wheel` 事件的 `ctrlKey` 为 `true`）。

## 交互状态

- 拖动过程中只更新内存状态并立即重绘，不要在每次 `pointermove` 里调用 `window.sproutWidget.setState`。
- 松手（`pointerup`）确认有位移后再调用一次 `setState` 持久化，点击按钮后同样调用一次 `setState`。
- 收到 `pointercancel` 时不提交未完成的拖动状态。
- 监听 `window` 上的 `sprout-widget-state` 事件同步远端或回灌状态，回调内只重绘和启停动画，不再反向调用 `setState`。

## 可改用示例

下面是一张完整的单画布立体灯塔卡片，可直接放进外壳运行，不依赖外部资源。按需要替换几何构建函数、配色和按钮即可改成其他立体场景。

```html
<article class="sc-card" data-category="travel" id="tower-card">
  <header class="sc-top">
    <span class="sc-kind">立体模型</span>
    <span class="sc-status">左右拖动旋转</span>
  </header>
  <div>
    <h2 class="sc-title">海角灯塔</h2>
    <p class="sc-sub">单画布透视投影，支持拖动观察和视角复位</p>
  </div>
  <canvas id="tower-cv" role="img" aria-label="可旋转的立体灯塔模型"
    style="display:block;width:100%;height:230px;border-radius:14px;background:var(--sc-inset);touch-action:pan-y;cursor:grab"></canvas>
  <div class="sc-row" style="gap:.5em">
    <button type="button" id="tower-spin"
      style="min-height:44px;min-width:44px;padding:0 14px;border:0;border-radius:12px;background:var(--sprout-widget-accent);color:var(--sprout-widget-on-accent);font-weight:600">暂停旋转</button>
    <button type="button" id="tower-reset"
      style="min-height:44px;min-width:44px;padding:0 14px;border:1px solid var(--sprout-widget-border);border-radius:12px;background:var(--sprout-widget-surface);color:var(--sprout-widget-text);font-weight:600">复位</button>
  </div>
</article>
<script>
(() => {
  const bridge = window.sproutWidget;
  const cv = document.getElementById("tower-cv");
  const spinBtn = document.getElementById("tower-spin");
  const ctx = cv.getContext("2d");
  if (!ctx) return;

  const reduced = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const defaults = { yaw: 0.45, auto: !reduced };
  let { yaw, auto } = Object.assign({}, defaults, bridge.getState(defaults));
  let dragging = false, moved = false, lastX = 0, raf = 0, lastT = 0;

  // Y 轴向上构建正立圆台与顶盖，投影到画布时翻转 Y 轴
  const faces = [];
  function addFrustum(y0, y1, r0, r1, n, role) {
    for (let i = 0; i < n; i++) {
      const a0 = (i / n) * Math.PI * 2, a1 = ((i + 1) / n) * Math.PI * 2;
      const p0 = [r0 * Math.cos(a0), y0, r0 * Math.sin(a0)];
      const p1 = [r0 * Math.cos(a1), y0, r0 * Math.sin(a1)];
      const p2 = [r1 * Math.cos(a1), y1, r1 * Math.sin(a1)];
      const p3 = [r1 * Math.cos(a0), y1, r1 * Math.sin(a0)];
      faces.push({ pts: r1 > 0.001 ? [p0, p1, p2, p3] : [p0, p1, [0, y1, 0]], role });
    }
  }
  function addCap(y, r, n, role) {
    for (let i = 0; i < n; i++) {
      const a0 = (i / n) * Math.PI * 2, a1 = ((i + 1) / n) * Math.PI * 2;
      faces.push({ pts: [[r * Math.cos(a0), y, r * Math.sin(a0)], [r * Math.cos(a1), y, r * Math.sin(a1)], [0, y, 0]], role });
    }
  }
  addFrustum(-1.05, -0.78, 0.88, 0.72, 10, "base");
  addCap(-0.78, 0.72, 10, "base");
  addFrustum(-0.78, -0.22, 0.50, 0.41, 10, "body");
  addFrustum(-0.22,  0.26, 0.41, 0.34, 10, "band");
  addFrustum( 0.26,  0.66, 0.34, 0.28, 10, "body");
  addFrustum( 0.66,  0.96, 0.26, 0.26, 8,  "lamp");
  addFrustum( 0.96,  1.32, 0.34, 0.00, 8,  "roof");

  const sparks = Array.from({ length: 14 }, (_, i) => ({
    a: (i / 14) * Math.PI * 2, r: 0.95 + (i % 3) * 0.22, y: -0.45 + (i % 5) * 0.36
  }));

  function palette() {
    return document.documentElement.dataset.theme === "dark"
      ? { base: [92, 106, 120], body: [218, 224, 232], band: [232, 102, 86], lamp: [255, 226, 132], roof: [54, 134, 142], glow: "rgba(255,222,120,.26)", spark: "rgba(180,224,255,.78)", shadow: "rgba(0,0,0,.34)" }
      : { base: [120, 134, 148], body: [246, 248, 250], band: [214, 72, 58], lamp: [255, 206, 84], roof: [18, 118, 122], glow: "rgba(245,180,45,.24)", spark: "rgba(24,132,144,.55)", shadow: "rgba(15,28,42,.15)" };
  }

  let w = 300, h = 230;
  function resize() {
    const rect = cv.getBoundingClientRect();
    w = Math.max(160, Math.round(rect.width || 300));
    h = Math.max(160, Math.round(rect.height || 230));
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    cv.width = Math.round(w * dpr);
    cv.height = Math.round(h * dpr);
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  }

  const pitch = 0.24, cam = 4.6, light = [0.45, 0.72, 0.53];
  function project(p) {
    const cy = Math.cos(yaw), sy = Math.sin(yaw), cp = Math.cos(pitch), sp = Math.sin(pitch);
    const x1 = p[0] * cy + p[2] * sy, z1 = -p[0] * sy + p[2] * cy;
    const y2 = p[1] * cp - z1 * sp, z2 = p[1] * sp + z1 * cp;
    const f = Math.min(w, h) * 1.18, s = f / (cam - z2);
    return [w / 2 + x1 * s, h * 0.54 - y2 * s, x1, y2, z2, s];
  }

  function draw() {
    const pal = palette();
    ctx.clearRect(0, 0, w, h);
    const ground = project([0, -1.06, 0]);
    ctx.fillStyle = pal.shadow;
    ctx.beginPath();
    ctx.ellipse(ground[0], ground[1], ground[5] * 0.92, ground[5] * 0.26, 0, 0, Math.PI * 2);
    ctx.fill();

    const items = [];
    for (const f of faces) {
      const q = f.pts.map(project);
      const ux = q[1][2] - q[0][2], uy = q[1][3] - q[0][3], uz = q[1][4] - q[0][4];
      const vx = q[q.length - 1][2] - q[0][2], vy = q[q.length - 1][3] - q[0][3], vz = q[q.length - 1][4] - q[0][4];
      const nx = vy * uz - vz * uy, ny = vz * ux - vx * uz, nz = vx * uy - vy * ux;
      const len = Math.hypot(nx, ny, nz) || 1;
      const cx = q.reduce((s, p) => s + p[2], 0) / q.length;
      const cy = q.reduce((s, p) => s + p[3], 0) / q.length;
      const cz = q.reduce((s, p) => s + p[4], 0) / q.length;
      if (nx * -cx + ny * -cy + nz * (cam - cz) <= 0) continue;
      const diff = Math.max(0, (nx * light[0] + ny * light[1] + nz * light[2]) / len);
      const shade = f.role === "lamp" ? 0.9 + 0.1 * diff : 0.42 + 0.58 * diff;
      items.push({ z: cz, kind: "face", q, rgb: pal[f.role], shade });
    }
    for (const sp of sparks) {
      const p = project([sp.r * Math.cos(sp.a), sp.y, sp.r * Math.sin(sp.a)]);
      items.push({ z: p[4], kind: "dot", x: p[0], y: p[1], r: Math.max(1.4, p[5] * 0.032) });
    }
    items.sort((a, b) => a.z - b.z);

    for (const item of items) {
      if (item.kind === "dot") {
        ctx.fillStyle = pal.spark;
        ctx.beginPath();
        ctx.arc(item.x, item.y, item.r, 0, Math.PI * 2);
        ctx.fill();
      } else {
        const [r, gr, b] = item.rgb.map(c => Math.min(255, Math.round(c * item.shade)));
        ctx.fillStyle = `rgb(${r},${gr},${b})`;
        ctx.beginPath();
        ctx.moveTo(item.q[0][0], item.q[0][1]);
        for (let i = 1; i < item.q.length; i++) ctx.lineTo(item.q[i][0], item.q[i][1]);
        ctx.closePath();
        ctx.fill();
      }
    }

    const lamp = project([0, 0.8, 0]);
    const g = ctx.createRadialGradient(lamp[0], lamp[1], 2, lamp[0], lamp[1], lamp[5] * 0.85);
    g.addColorStop(0, pal.glow);
    g.addColorStop(1, "transparent");
    ctx.fillStyle = g;
    ctx.beginPath();
    ctx.arc(lamp[0], lamp[1], lamp[5] * 0.85, 0, Math.PI * 2);
    ctx.fill();
  }

  function syncUI() {
    spinBtn.textContent = auto ? "暂停旋转" : "自动旋转";
    spinBtn.setAttribute("aria-pressed", String(auto));
  }
  function stop() { if (raf) { cancelAnimationFrame(raf); raf = 0; } }
  function step(now) {
    raf = 0;
    const dt = lastT ? Math.min((now - lastT) / 1000, 0.05) : 0;
    lastT = now;
    if (auto && !dragging) yaw = (yaw + dt * 0.65) % (Math.PI * 2);
    draw();
    if (auto && !dragging) raf = requestAnimationFrame(step);
  }
  function start() { if (!raf && auto && !dragging) { lastT = 0; raf = requestAnimationFrame(step); } }
  function save() { bridge.setState({ yaw: Number(yaw.toFixed(3)), auto }); }

  cv.addEventListener("pointerdown", e => {
    if (!e.isPrimary || e.button > 0) return;
    dragging = true; moved = false; lastX = e.clientX;
    cv.style.cursor = "grabbing";
    try { cv.setPointerCapture(e.pointerId); } catch {}
    stop();
  });
  cv.addEventListener("pointermove", e => {
    if (!dragging) return;
    const dx = e.clientX - lastX;
    if (Math.abs(dx) > 0.5) moved = true;
    lastX = e.clientX;
    yaw += dx * 0.012;
    draw();
  });
  function endDrag(e, commit) {
    if (!dragging) return;
    dragging = false;
    cv.style.cursor = "grab";
    if (cv.hasPointerCapture?.(e.pointerId)) cv.releasePointerCapture(e.pointerId);
    if (commit && moved) save();
    start();
  }
  cv.addEventListener("pointerup", e => endDrag(e, true));
  cv.addEventListener("pointercancel", e => endDrag(e, false));

  spinBtn.onclick = () => { auto = !auto; syncUI(); save(); auto ? start() : (stop(), draw()); };
  document.getElementById("tower-reset").onclick = () => { yaw = defaults.yaw; auto = defaults.auto; syncUI(); save(); draw(); auto ? start() : stop(); };
  window.addEventListener("sprout-widget-state", e => {
    const s = e.detail.state || {};
    if (typeof s.yaw === "number") yaw = s.yaw;
    if (typeof s.auto === "boolean") auto = s.auto;
    syncUI(); draw(); auto ? start() : stop();
  });

  new ResizeObserver(() => { resize(); draw(); }).observe(cv);
  new MutationObserver(() => draw()).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
  resize(); syncUI(); draw(); start();
})();
</script>
```

## 完成前检查

1. 首帧画面不为空，不依赖用户先点按才显示主体。
2. 朝向正确，模型正立且左右拖动方向符合直觉。
3. 主体完整落在画布内，旋转时顶部和底部都不被裁切。
4. 标题、说明、状态标签和按钮不被画布或装饰遮挡。
5. 窄屏下按钮可换行、画布不横向溢出。
6. 浅色和深色主题下主体轮廓和文字都清晰可读。
