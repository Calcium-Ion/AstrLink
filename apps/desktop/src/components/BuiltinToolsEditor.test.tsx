// @vitest-environment happy-dom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { beforeEach, afterEach, expect, it, vi } from "vitest";
import keenableLogo from "@/assets/keenable-logo.svg";
import {
  defaultBuiltinTools,
  type BuiltinTools,
  type BuiltinToolKind,
} from "@/builtin-tools-model";
import { applyLocale } from "@/i18n";
import type { RoutableService } from "@/service-model";
import { BuiltinToolsEditor } from "./BuiltinToolsEditor";
import { settleClosedLayer } from "../lib/test-layer-settle";

const action = vi.hoisted(() => vi.fn());
vi.mock("@/bridge", () => ({ builtinToolAction: action }));
let root: Root, container: HTMLDivElement;
beforeEach(async () => {
  await applyLocale("zh-CN");
  (
    globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;
  action
    .mockReset()
    .mockResolvedValue({ configured: true, ok: true, duration_ms: 12 });
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
});
afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
});
async function choose(label: string, option: string) {
  const trigger = document.querySelector<HTMLButtonElement>(
    `button[role="combobox"][aria-label="${label}"]`,
  )!;
  await act(async () => {
    trigger.dispatchEvent(
      new PointerEvent("pointerdown", {
        bubbles: true,
        button: 0,
        pointerType: "mouse",
      }),
    );
    await Promise.resolve();
  });
  const options = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ].map((item) => item.textContent?.trim());
  const item = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ].find((candidate) => candidate.textContent?.trim() === option);
  if (option)
    expect(item, `Available options: ${options.join(", ")}`).toBeDefined();
  if (!item) return options;
  await act(async () => {
    item.click();
    await Promise.resolve();
  });
  await settleClosedLayer();
  return options;
}

async function enter(label: string, value: string) {
  const input = document.querySelector<HTMLInputElement>(
    `input[aria-label="${label}"]`,
  )!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(
      HTMLInputElement.prototype,
      "value",
    )!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () =>
    input.dispatchEvent(new FocusEvent("focusout", { bubbles: true })),
  );
}

const responses = {
  protocol: "openai.responses",
  mode: "native" as const,
  streaming: true,
};
const services: RoutableService[] = [
  {
    id: "newapi_main",
    name: "主站",
    kind: "newapi",
    enabled: true,
    models: ["gpt-5.5"],
    capabilities: [responses],
  },
  {
    id: "codex_team",
    name: "Codex 团队",
    kind: "codex_subscription",
    enabled: true,
    models: ["gpt-5.6-sol"],
    capabilities: [responses],
  },
  {
    id: "claude_main",
    name: "Claude",
    kind: "anthropic",
    enabled: true,
    models: ["claude-sonnet"],
    capabilities: [responses],
  },
  {
    id: "minimax_plan",
    name: "MiniMax 订阅",
    kind: "minimax_coding",
    enabled: true,
    models: ["MiniMax-M3"],
    capabilities: [],
  },
  {
    id: "images_only",
    name: "绘图站",
    kind: "openai_compatible",
    enabled: true,
    models: ["gpt-image-1"],
    capabilities: [],
  },
];

const field = (label: string) =>
  document.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`);
async function click(label: string, scope: ParentNode = document) {
  const button = [...scope.querySelectorAll<HTMLButtonElement>("button")].find(
    (btn) =>
      btn.getAttribute("aria-label") === label || btn.textContent === label,
  );
  expect(button, label).toBeDefined();
  await act(async () => button!.click());
}
async function close(label: string) {
  await click(label);
  await settleClosedLayer();
}
async function renderTools(initial = defaultBuiltinTools()) {
  const changed = vi.fn();
  const credentials = vi.fn();
  function Editor() {
    const [value, setValue] = useState(initial);
    const [kind, setKind] = useState<BuiltinToolKind>("web_search");
    return (
      <BuiltinToolsEditor
        kind={kind}
        onKindChange={setKind}
        value={value}
        services={services}
        disabled={false}
        onChange={(next, key) => {
          if (key) credentials(kind, key);
          changed(next);
          setValue(next);
        }}
      />
    );
  }
  await act(async () => root.render(<Editor />));
  return {
    changed,
    credentials,
    latest: () => changed.mock.lastCall![0] as BuiltinTools,
  };
}
async function add(name: string, search: boolean) {
  const title = search ? "网页搜索" : "图片生成";
  await click("添加服务");
  await enter("服务名称", name);
  if (search) {
    await click(name === "Exa (EU)" ? "Exa" : name);
    if (name === "Exa (EU)") await click("欧盟");
  } else await enter("图片生成绘图模型", name);
  await enter(title + " API 密钥", "key-" + name);
  await close("保存服务");
}
it("offers five direct provider choices and keeps the region, custom address and edited name in the draft", async () => {
  const { changed } = await renderTools();
  await click("添加服务");
  const picker = document.querySelector(
    '[role="radiogroup"][aria-label="网页搜索提供商"]',
  )!;
  expect(
    [...picker.querySelectorAll('[role="radio"]')].map((el) =>
      el.getAttribute("aria-label"),
    ),
  ).toEqual(["Tavily", "Exa", "DeepSeek", "Keenable", "自定义"]);
  expect(field("服务名称")?.value).toBe("Tavily");
  await click("Exa", picker);
  expect(field("网页搜索 API 地址")?.value).toBe("https://api.exa.ai");
  await enter("网页搜索 API 密钥", "draft-key");
  await click("欧盟");
  expect(field("网页搜索 API 密钥")?.value).toBe("");
  expect(field("网页搜索 API 地址")?.value).toBe("https://api.eu.exa.ai");
  expect(field("服务名称")?.value).toBe("Exa (EU)");
  await enter("服务名称", "工作搜索");
  await click("自定义", picker);
  await enter("网页搜索 API 地址", "https://search.example/web");
  await click("Exa", picker);
  expect(field("网页搜索 API 地址")?.value).toBe("https://api.eu.exa.ai");
  await click("默认");
  expect(field("网页搜索 API 地址")?.value).toBe("https://api.exa.ai");
  await click("自定义", picker);
  expect(field("网页搜索 API 地址")?.value).toBe("https://search.example/web");
  expect(field("服务名称")?.value).toBe("工作搜索");
  await close("取消");
  expect(changed).not.toHaveBeenCalled();
  expect(action).not.toHaveBeenCalled();
});
it("uses the bundled Keenable mark in the service row, picker and search lens", async () => {
  await renderTools({
    ...defaultBuiltinTools(),
    web_search: {
      enabled: true,
      backend: "external",
      base_url: "https://api.keenable.ai",
    },
  });
  const marks = (scope: ParentNode) =>
    [...scope.querySelectorAll("img")].filter(
      (img) => img.getAttribute("src") === keenableLogo,
    );
  expect(marks(container)).toHaveLength(1);
  await click("编辑 Keenable");
  expect(marks(document.querySelector('[role="dialog"]')!)).toHaveLength(2);
  await close("取消");
});
it("suggests distinct names without renaming an existing service", async () => {
  await renderTools({
    ...defaultBuiltinTools(),
    web_search: {
      enabled: false,
      backend: "external",
      base_url: "https://api.tavily.com",
    },
  });
  await click("添加服务");
  expect(field("服务名称")?.value).toBe("Tavily 2");
  await close("取消");
  await click("编辑 Tavily");
  await click("DeepSeek");
  expect(field("服务名称")?.value).toBe("Tavily");
  await close("取消");
});
it("keeps named external credentials separate across switches, enablement and reloads", async () => {
  const { changed, latest, credentials } = await renderTools();
  expect(container.textContent).toContain("还没有网页搜索服务");
  expect(action).not.toHaveBeenCalled();
  await add("Exa", true);
  const first = latest().web_search.profile_id;
  expect(credentials).toHaveBeenCalledWith("web_search", {
    profile_id: first,
    secret: "key-Exa",
  });
  await click("启用网页搜索接管");
  await add("Keenable", true);
  expect(latest().web_search.profiles?.map((p) => p.base_url)).toEqual([
    "https://api.keenable.ai",
    "https://api.exa.ai",
  ]);
  expect(latest().web_search.profile_id).toBe(first);
  await click("设为当前");
  const search = latest().web_search;
  expect(search.profile_id).toBe(search.profiles?.[0].id);
  expect(search.profile_id).not.toBe(first);
  expect(search.enabled).toBe(true);
  await click("图片生成");
  await add("image-one", false);
  const imageFirst = latest().image_generation.profile_id;
  await add("image-two", false);
  await click("设为当前");
  await click("启用图片生成接管");
  const images = latest().image_generation;
  expect(images.enabled).toBe(true);
  expect(images.profile_id).not.toBe(imageFirst);
  expect(images.profiles?.[0].model).toBe("image-two");
  expect(
    new Set([first, search.profile_id, imageFirst, images.profile_id]).size,
  ).toBe(4);
  expect(latest().web_search).toEqual(search);
  await click("网页搜索");
  await click("启用网页搜索接管");
  expect(latest().web_search).toEqual({ ...search, enabled: false });
  expect(latest().image_generation).toEqual(images);
  expect(JSON.stringify(changed.mock.calls)).not.toContain("key-");
  expect(action.mock.calls.some(([, op]) => op === "test")).toBe(false);
  await renderTools(JSON.parse(JSON.stringify(latest())));
  expect(container.querySelector("tbody tr")?.textContent).toContain("已选中");
  await click("图片生成");
  expect(container.querySelector("tbody tr")?.textContent).toContain("使用中");
});
it("migrates legacy search on edit and never uses an existing key at a new address", async () => {
  action.mockResolvedValue({ configured: true });
  const { changed, latest, credentials } = await renderTools({
    ...defaultBuiltinTools(),
    web_search: {
      enabled: true,
      backend: "external",
      base_url: "https://api.exa.ai",
    },
  });
  expect(action).toHaveBeenCalledWith("web_search", "status", {
    profile_id: "legacy",
  });
  await click("编辑 Exa");
  expect(field("网页搜索 API 密钥")?.value).toBe("");
  await enter("服务名称", "Exa 1");
  await close("保存服务");
  expect(latest().web_search.profile_id).toBe("legacy");
  expect(credentials).not.toHaveBeenCalled();
  await click("编辑 Exa 1");
  await click("DeepSeek");
  await click("保存服务");
  expect(document.body.textContent).toContain("请为此地址填写 API 密钥");
  expect(changed).toHaveBeenCalledTimes(1);
  await enter("网页搜索 API 密钥", "different-key");
  await close("保存服务");
  expect(latest().web_search.profile_id).not.toBe("legacy");
  expect(credentials).toHaveBeenCalledWith("web_search", {
    profile_id: latest().web_search.profile_id,
    secret: "different-key",
  });
  await click("编辑 Exa 1");
  await click("清除");
  await close("取消");
  expect(changed).toHaveBeenCalledTimes(2);
  await click("编辑 Exa 1");
  await click("清除");
  await close("保存服务");
  expect(latest().web_search.enabled).toBe(false);
});
it("explains supported search APIs and only tests the requested row after confirmation", async () => {
  const { changed, latest } = await renderTools();
  await click("web_search 映射说明");
  for (const host of [
    "api.exa.ai",
    "api.eu.exa.ai",
    "api.deepseek.com",
    "api.keenable.ai",
    "Tavily",
  ])
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
      host,
    );
  await close("web_search 映射说明");
  await add("Keenable", true);
  await add("Exa (EU)", true);
  await click("测试 Exa (EU)");
  expect(document.body.textContent).toContain("可能产生费用");
  expect(action.mock.calls.some(([, op]) => op === "test")).toBe(false);
  await close("测试工具");
  expect(action).toHaveBeenCalledWith("web_search", "test", {
    enabled: true,
    backend: "external",
    base_url: "https://api.eu.exa.ai",
    profile_id: latest().web_search.profiles?.[0].id,
  });
  expect(container.textContent).toContain("工具可用");
  expect(changed).toHaveBeenCalledTimes(2);
});
it("keeps edits in the dialog, validates names, and disables only the removed current service", async () => {
  const { latest, changed } = await renderTools();
  await add("Exa", true);
  await click("启用网页搜索接管");
  await click("添加服务");
  await enter("服务名称", "Exa");
  await click("保存服务");
  expect(document.body.textContent).toContain("请使用不同的服务名称");
  await close("取消");
  await add("DeepSeek", true);
  await click("删除 DeepSeek");
  await close("取消");
  expect(changed).toHaveBeenCalledTimes(3);
  await click("删除 Exa");
  await close("删除服务");
  expect(latest().web_search.enabled).toBe(false);
  expect(latest().web_search.profiles?.map((p) => p.name)).toEqual([
    "DeepSeek",
  ]);
  await click("删除 DeepSeek");
  await close("删除服务");
  expect(latest()).toEqual(defaultBuiltinTools());
});
it("filters Codex and New API providers, keeps per-backend drafts and discards unsaved secrets", async () => {
  const { latest, changed } = await renderTools();
  await click("添加服务");
  await enter("服务名称", "团队");
  await enter("网页搜索 API 密钥", "unsaved");
  await click("提供商接口");
  const options = await choose("网页搜索提供商", "CodexCodex 团队");
  expect(options.join(" ")).toContain("主站");
  expect(options.join(" ")).not.toContain("Claude");
  await enter("网页搜索执行模型", "gpt-5.6-sol");
  await click("外部 API");
  expect(field("网页搜索 API 密钥")?.value).toBe("unsaved");
  await click("提供商接口");
  expect(field("网页搜索执行模型")?.value).toBe("gpt-5.6-sol");
  expect(changed).not.toHaveBeenCalled();
  await close("保存服务");
  expect(latest().web_search.profiles?.[0]).toMatchObject({
    backend: "service_search",
    service_id: "codex_team",
    model: "gpt-5.6-sol",
  });
  expect(action).not.toHaveBeenCalled();
});
it("keeps chat and image models separate, including the MiniMax suggestions", async () => {
  const { changed, latest } = await renderTools({
    ...defaultBuiltinTools(),
    image_generation: {
      enabled: true,
      backend: "upstream",
      service_id: "newapi_main",
      model: "gpt-5",
    },
  });
  await click("图片生成");
  await click("编辑 newapi_main");
  expect(field("图片生成执行模型")?.value).toBe("gpt-5");
  await click("提供商接口");
  const options = await choose("图片生成提供商", "主站");
  expect(options.join(" ")).toContain("绘图站");
  expect(options.join(" ")).not.toContain("Claude");
  await enter("图片生成绘图模型", "gpt-image-1");
  await click("Responses");
  expect(field("图片生成执行模型")?.value).toBe("gpt-5");
  await click("提供商接口");
  expect(field("图片生成绘图模型")?.value).toBe("gpt-image-1");
  expect(changed).not.toHaveBeenCalled();
  await close("保存服务");
  expect(latest().image_generation.profiles?.[0]).toMatchObject({
    backend: "service_images",
    service_id: "newapi_main",
    model: "gpt-image-1",
  });
  await click("编辑 newapi_main");
  await choose("图片生成提供商", "MinimaxMiniMax 订阅");
  const model = field("图片生成绘图模型")!;
  expect(model.value).toBe("");
  await act(async () => {
    model.focus();
    model.click();
  });
  expect(model.getAttribute("aria-expanded")).toBe("true");
  expect(
    [...document.querySelectorAll('[role="option"]')].map((option) =>
      option.getAttribute("aria-label"),
    ),
  ).toEqual(["image-01", "image-01-live"]);
});

it("keeps a service without a key editable but never activates it for live requests", async () => {
  action.mockResolvedValue({ configured: false });
  await renderTools({
    ...defaultBuiltinTools(),
    web_search: {
      backend: "external",
      enabled: false,
      base_url: "https://api.exa.ai",
    },
  });
  expect(container.textContent).toContain("未配置密钥");
  expect(
    container.querySelector<HTMLButtonElement>(
      '[aria-label="启用网页搜索接管"]',
    )!.disabled,
  ).toBe(true);
  expect(
    container.querySelector<HTMLButtonElement>('[aria-label="测试 Exa"]')!
      .disabled,
  ).toBe(true);
  await click("编辑 Exa");
  expect(field("网页搜索 API 密钥")).not.toBeNull();
  await close("取消");
});
