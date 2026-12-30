import type { SkinDrawing } from "@/lib/skin-theme";

const shapes = new Set(["g", "path", "circle", "ellipse", "rect", "line", "polyline", "polygon"]);
const attributes = new Set(["d", "cx", "cy", "r", "rx", "ry", "x", "y", "x1", "y1", "x2", "y2", "width", "height", "points", "transform",
  "fill", "fill-rule", "fill-opacity", "clip-rule", "stroke", "stroke-width", "stroke-linecap", "stroke-linejoin", "stroke-miterlimit",
  "stroke-dasharray", "stroke-dashoffset", "stroke-opacity", "opacity"]);

function markup(element: Element): string {
  const name = element.localName;
  if (!shapes.has(name)) throw new Error("皮肤图标含有不支持的内容。");
  return `<${name}${paint(element)}>${[...element.children].map(markup).join("")}</${name}>`;
}

function paint(element: Element) {
  return [...element.attributes].filter(({ name }) => attributes.has(name))
    .map(({ name, value }) => ` ${name}="${value.replace(/[&"<>]/g, (sign) => `&#${sign.charCodeAt(0)};`)}"`).join("");
}

/**
 * An icon file as plain shapes for drawing inside the page. The service has checked it already (`docs/tech/skins.md`);
 * it is built again from known shapes and attributes, so nothing else can reach the page.
 */
export function cleanDrawing(source: string): SkinDrawing {
  const root = new DOMParser().parseFromString(source, "image/svg+xml").documentElement;
  const viewBox = root.getAttribute("viewBox")?.trim();
  if (root.localName !== "svg" || !viewBox || !/^[\d\s.,+-]+$/.test(viewBox)) throw new Error("皮肤图标无法读取。");
  root.removeAttribute("width");
  root.removeAttribute("height");
  return { viewBox, body: `<g${paint(root)}>${[...root.children].map(markup).join("")}</g>` };
}
