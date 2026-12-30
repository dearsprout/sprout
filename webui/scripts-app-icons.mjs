// Regenerate with node webui/scripts-app-icons.mjs from the repository root.
import fs from "node:fs";
import {createElement} from "react";
import {renderToStaticMarkup} from "react-dom/server";
import * as glyphs from "lucide-react";
const names = {
  Plus:"添加", Minus:"减少", X:"关闭", Check:"确认", CircleCheck:"已完成", Circle:"未完成", Trash2:"删除",
  Pencil:"编辑", Copy:"复制", Save:"保存", Undo2:"撤销", RefreshCw:"重新读取", RotateCcw:"重置",
  Search:"搜索", ListFilter:"筛选", ArrowUpDown:"排序", SlidersHorizontal:"调整", Settings:"设置", Ellipsis:"更多操作",
  ChevronLeft:"上一步", ChevronRight:"下一步", ChevronDown:"展开", ChevronUp:"收起", ArrowLeft:"返回", ArrowRight:"前往",
  List:"列表", ListChecks:"清单", LayoutGrid:"网格", Calendar:"日期", Clock:"时间", Timer:"计时", Bell:"提醒",
  Bookmark:"收藏", BookOpen:"阅读", NotebookPen:"笔记", FileText:"文档", Folder:"文件夹", Link:"链接", Clipboard:"剪贴板",
  Star:"星标", Heart:"喜欢", Target:"目标", Flag:"标记", Tag:"标签", MapPin:"地点", User:"个人", Users:"成员",
  Info:"说明", TriangleAlert:"警告", CircleHelp:"帮助", Eye:"查看", EyeOff:"隐藏", Lock:"锁定", Inbox:"收件箱",
  ChartColumn:"柱状图", ChartLine:"趋势", ChartPie:"占比", Wallet:"收支", Calculator:"计算", CloudSun:"天气",
  Play:"开始", Pause:"暂停", Square:"停止", Image:"图片", Download:"下载", Upload:"上传",
  Flame:"连续记录", Trophy:"成就", Sparkles:"助理整理", Send:"发送", Layers:"分组", Columns3:"看板", TrendingUp:"上升", TrendingDown:"下降",
  House:"居家", ShoppingBag:"购物", ShoppingCart:"采购", Utensils:"餐饮", Coffee:"咖啡", ChefHat:"烹饪", TrainFront:"火车", Plane:"飞机", Car:"驾车",
  Bed:"住宿", Footprints:"步行", Dumbbell:"训练", Scale:"体重", Pill:"用药", Sun:"白天", Moon:"夜间", Zap:"用电", Film:"影视", Music:"音乐",
  Gamepad2:"游戏", Camera:"拍摄", Gift:"礼物", Briefcase:"工作", GraduationCap:"学习", Languages:"语言", Quote:"摘录", Shuffle:"打乱"
};
const source="internal/features/apps/contract/sprout-app.css";
const mark="/* Generated Lucide masks";
let css = fs.readFileSync(source,"utf8").split(mark)[0] + mark + " */\n/*\n" + fs.readFileSync("webui/node_modules/lucide-react/LICENSE","utf8") + "\n*/\n";
let md="# 应用图标\n\n使用 `<span class=\"sp-icon\" data-icon=\"plus\" aria-hidden=\"true\"></span>`，独立按钮另加中文 aria-label。Lucide（ISC，部分源自 Feather，MIT），许可全文随样式分发。\n\n| 名称 | 用途 |\n| --- | --- |\n";
for (const [key,label] of Object.entries(names)) {
  const name=key.replace(/([a-z])([A-Z0-9])/g,"$1-$2").toLowerCase();
  const svg=renderToStaticMarkup(createElement(glyphs[key],{size:24,strokeWidth:1.8})).replace(/ class="[^"]*"/,"");
  css+='.sp-icon[data-icon="'+name+'"] { --icon: url("data:image/svg+xml;base64,'+Buffer.from(svg).toString("base64")+'"); }\n';
  md+="| `"+name+"` | "+label+" |\n";
  // Ratings and saved states also need a solid shape.
  if (["star","heart","bookmark"].includes(name)) {
    css+='.sp-icon[data-icon="'+name+'-fill"] { --icon: url("data:image/svg+xml;base64,'+Buffer.from(svg.replace('fill="none"','fill="currentColor"')).toString("base64")+'"); }\n';
    md+="| `"+name+"-fill` | "+label+"（实心） |\n";
  }
}
fs.writeFileSync(source,css);
fs.writeFileSync("extensions/skills/sprout-app-building/references/icons.md",md);
