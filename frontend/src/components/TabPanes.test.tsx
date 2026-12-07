import { renderToString } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { TabPanes } from "./TabPanes";

// Tab 保活：所有 Tab 常驻挂载（切换不卸载，页码/筛选/滚动/结果不丢），只有激活的可见。
describe("TabPanes", () => {
  const items = [{ id: "a" }, { id: "b" }, { id: "c" }];
  const render = (t: { id: string }, active: boolean) => <span>{`${t.id}:${active}`}</span>;

  it("渲染全部 Tab，只有激活的可见", () => {
    const html = renderToString(<TabPanes items={items} activeId="b" render={render} />);
    expect(html.match(/class="tab-pane"/g)).toHaveLength(1);
    expect(html.match(/class="tab-pane hidden"/g)).toHaveLength(2);
    expect(html).toContain("b:true");
    expect(html).toContain("a:false");
    expect(html).toContain("c:false");
    // 隐藏的 Tab 移出可访问性树
    expect(html.match(/aria-hidden="true"/g)).toHaveLength(2);
  });

  it("没有 Tab 时显示空状态", () => {
    const html = renderToString(<TabPanes items={[]} activeId={null} render={render} />);
    expect(html).toContain("empty-tab-state");
    expect(html).not.toContain("tab-pane");
  });

  it("激活 ID 不在清单中时全部隐藏而不报错", () => {
    const html = renderToString(<TabPanes items={items} activeId={null} render={render} />);
    expect(html.match(/class="tab-pane hidden"/g)).toHaveLength(3);
  });

  it("有 Tab 但没有可见 Tab 时显示空状态（切到一个还没有 Tab 的连接）", () => {
    // 全部隐藏又没有空状态提示的话，内容区是一片空白
    const html = renderToString(<TabPanes items={items} activeId={null} render={render} />);
    expect(html).toContain("empty-tab-state");
    expect(html.match(/class="tab-pane hidden"/g)).toHaveLength(3);
  });

  it("有可见 Tab 时不显示空状态", () => {
    const html = renderToString(<TabPanes items={items} activeId="a" render={render} />);
    expect(html).not.toContain("empty-tab-state");
  });
});
