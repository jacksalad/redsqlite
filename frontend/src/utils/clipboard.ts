/**
 * 写文本到剪贴板。优先用 Clipboard API；它失败时（权限被拒、非安全上下文）回退到
 * 隐藏 textarea + execCommand——WebView 里的权限行为随宿主而异，两条路都留着。
 */
export async function copyText(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return;
    } catch {
      // 交给下面的回退
    }
  }
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.setAttribute("readonly", "");
  // textarea 必须留在渲染树里才选得中（display:none 不行），用固定定位 + 全透明挪出视野
  ta.style.position = "fixed";
  ta.style.top = "0";
  ta.style.opacity = "0";
  document.body.appendChild(ta);
  const ok = document.execCommand("copy");
  ta.remove();
  if (!ok) throw new Error("系统拒绝了剪贴板访问");
}
