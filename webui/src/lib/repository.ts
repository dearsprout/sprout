export const repository = "https://github.com/dearsprout/sprout";

/** 报告问题: the issue list opens in the browser; the Mac shell hands it to the default browser. */
export function openIssues() {
  window.open(`${repository}/issues`, "_blank", "noopener,noreferrer");
}

/** 下载 Mac 应用: the newest release with its files. */
export function openDownloads() {
  window.open(`${repository}/releases/latest`, "_blank", "noopener,noreferrer");
}
