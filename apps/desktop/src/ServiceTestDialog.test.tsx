// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  testService: vi.fn(),
  cancelServiceTest: vi.fn(),
  notifyError: vi.fn(),
  failRendering: false,
}));
vi.mock("./bridge", () => ({
  testService: mocks.testService,
  cancelServiceTest: mocks.cancelServiceTest,
  SERVICE_TEST_CANCELLED_ERROR: "service_test_cancelled",
  SERVICE_TEST_ALREADY_RUNNING_ERROR: "service_test_already_running",
  SERVICE_TEST_INVALID_ID_ERROR: "service_test_invalid_id",
}));
vi.mock("./notify", () => ({ notify: { error: mocks.notifyError } }));
vi.mock("./components/MarkdownRenderer", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("./components/MarkdownRenderer")>();
  return {
    default: (props: { content: string }) => {
      if (mocks.failRendering)
        throw new Error("Simulated response parser failure");
      return <actual.default {...props} />;
    },
  };
});

import { AppErrorBoundary } from "./AppErrorBoundary";
import { settleClosedLayer } from "./lib/test-layer-settle";
import { ServiceTestDialog } from "./ServiceTestDialog";
import type { Service } from "./service-model";
import { testableCapabilities } from "./service-test-model";

const service: Service = {
  id: "service_test",
  name: "Test provider",
  kind: "openai",
  enabled: true,
  models: ["test-model"],
  capabilities: [{ protocol: "openai.chat", mode: "native", streaming: true }],
  http: { base_url: "https://example.com", auth: { scheme: "none" } },
  created_at: "2026-09-22T00:00:00Z",
  updated_at: "2026-09-22T00:00:00Z",
};
let root: Root;
let container: HTMLDivElement;

beforeEach(() => {
  (
    globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;
  mocks.testService.mockReset();
  mocks.cancelServiceTest.mockReset();
  mocks.notifyError.mockReset();
  mocks.failRendering = false;
  vi.spyOn(console, "error").mockImplementation(() => undefined);
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  container.remove();
  vi.restoreAllMocks();
});

function button(text: string) {
  return [
    ...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'),
  ].find(
    (item) =>
      item.textContent === text ||
      (text === "开始测试" && item.textContent === "重新测试"),
  )!;
}

const modelInput = () =>
  document.querySelector<HTMLInputElement>('input[aria-label="测试模型"]')!;
const modelOptions = () => [
  ...document.querySelectorAll<HTMLElement>(
    '[role="listbox"][aria-label="测试模型"] [role="option"]',
  ),
];

const droid: Service = {
  ...service,
  kind: "droid_subscription",
  http: undefined,
  subscription: { provider: "factory_droid", status: "connected" },
  models: ["deepseek-v4.1-flash-1214", "muse-spark-1.3", "ergo-1.0"],
  model_protocols: [{ model: "ergo-1.0", protocol: "anthropic.messages" }],
  capabilities: [
    { protocol: "anthropic.messages", mode: "native", streaming: true },
    { protocol: "openai.responses", mode: "native", streaming: true },
    { protocol: "openai.chat", mode: "native", streaming: true },
  ],
};

async function openDroidDialog() {
  mocks.testService.mockImplementation(async (_id, input) => ({
    ...input,
    service_id: droid.id,
    ok: true,
    status_code: 200,
    duration_ms: 1,
    output: "OK",
  }));
  await act(async () =>
    root.render(<ServiceTestDialog service={droid} onClose={() => {}} />),
  );
}

const singleProtocolSelect = () =>
  document.querySelector<HTMLButtonElement>(
    'aside button[aria-label="测试协议"]',
  )!;

async function chooseTestProtocol(select: HTMLButtonElement, protocol: string) {
  await act(async () => select.click());
  const option = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ].find((item) => item.textContent === protocol)!;
  await act(async () => option.click());
  await settleClosedLayer();
}

it("updates the Droid default when the model changes and honors a manual test protocol", async () => {
  await openDroidDialog();
  expect(singleProtocolSelect().title).toBe("openai.chat");
  await act(async () => modelInput().click());
  await act(async () => modelOptions()[1].click());
  expect(singleProtocolSelect().title).toBe("openai.responses");
  await chooseTestProtocol(singleProtocolSelect(), "openai.chat");
  await act(async () => button("开始测试").click());
  expect(mocks.testService).toHaveBeenLastCalledWith(
    droid.id,
    expect.objectContaining({
      model: "muse-spark-1.3",
      protocol: "openai.chat",
    }),
    expect.any(String),
  );
  await typeModel(modelInput(), "ergo-1.0");
  expect(singleProtocolSelect().title).toBe("anthropic.messages");
  await act(async () => button("开始测试").click());
  expect(mocks.testService).toHaveBeenLastCalledWith(
    droid.id,
    expect.objectContaining({
      model: "ergo-1.0",
      protocol: "anthropic.messages",
    }),
    expect.any(String),
  );
});

it.each([false, true])(
  "defaults Droid batches to each model's protocol (single override=%s)",
  async (override) => {
    await openDroidDialog();
    if (override) {
      await chooseTestProtocol(singleProtocolSelect(), "openai.responses");
      expect(singleProtocolSelect().title).toBe("openai.responses");
    }
    await act(async () => button("批量模型").click());
    await act(async () => button("测试 3 个模型").click());
    expect(
      mocks.testService.mock.calls.map(([, input]) => [
        input.model,
        input.protocol,
      ]),
    ).toEqual([
      ["deepseek-v4.1-flash-1214", "openai.chat"],
      ["muse-spark-1.3", "openai.responses"],
      ["ergo-1.0", "anthropic.messages"],
    ]);
  },
);

it("only applies a Droid batch override selected in batch settings", async () => {
  await openDroidDialog();
  await chooseTestProtocol(singleProtocolSelect(), "openai.responses");
  await act(async () => button("批量模型").click());
  const settings = [
    ...document.querySelectorAll<HTMLButtonElement>(
      '[data-testid="batch-model-tests"] button',
    ),
  ].find((item) => item.textContent === "测试配置")!;
  await act(async () => settings.click());
  const select = document.querySelector<HTMLButtonElement>(
    '[data-slot="popover-content"] button[aria-label="测试协议"]',
  )!;
  expect(select.title).toBe("逐模型选择原生协议");
  await chooseTestProtocol(select, "openai.chat");
  await act(async () =>
    document.activeElement!.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
    ),
  );
  await settleClosedLayer();
  await act(async () => button("测试 3 个模型").click());
  expect(
    mocks.testService.mock.calls.map(([, input]) => input.protocol),
  ).toEqual(["openai.chat", "openai.chat", "openai.chat"]);
  await act(async () => button("单模型").click());
  expect(singleProtocolSelect().title).toBe("openai.responses");
});

it.each([false, true])(
  "tests Vertex models in their native format (stream=%s)",
  async (stream) => {
    const vertex: Service = {
      ...service,
      kind: "vertex",
      models: [
        "gemini-test",
        "claude-test@20260101",
        "meta/llama-test-maas",
        "custom",
      ],
      model_protocols: [{ model: "custom", protocol: "openai.chat" }],
      capabilities: [
        {
          protocol: "openai.responses",
          mode: "native",
          streaming: true,
          convert_to: "google.generate_content",
        },
      ],
    };
    expect(
      testableCapabilities(vertex).map((item) => item.protocol),
    ).not.toContain("openai.responses");
    mocks.testService.mockResolvedValue({
      service_id: service.id,
      protocol: "google.generate_content",
      model: vertex.models[0],
      stream: true,
      ok: true,
      status_code: 200,
      duration_ms: 1,
      output: "OK",
    });
    await act(async () =>
      root.render(<ServiceTestDialog service={vertex} onClose={() => {}} />),
    );
    await act(async () => {
      if (!stream)
        document.querySelector<HTMLButtonElement>('[role="switch"]')!.click();
      const prompt = document.querySelector<HTMLTextAreaElement>("textarea")!;
      Object.getOwnPropertyDescriptor(
        HTMLTextAreaElement.prototype,
        "value",
      )!.set!.call(prompt, "keep my prompt");
      prompt.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(document.querySelector('button[aria-label="测试协议"]')).toBeNull();
    for (const [index, protocol] of [
      "google.generate_content",
      "anthropic.messages",
      "openai.chat",
      "openai.chat",
    ].entries()) {
      if (index > 0) {
        await act(async () => modelInput().click());
        await act(async () => modelOptions()[index].click());
      }
      await act(async () => button("开始测试").click());
      expect(mocks.testService).toHaveBeenLastCalledWith(
        service.id,
        {
          protocol,
          model: vertex.models[index],
          stream,
          prompt: "keep my prompt",
        },
        expect.any(String),
      );
    }
    await typeModel(modelInput(), "unknown");
    expect(button("开始测试").disabled).toBe(true);
    expect(document.body.textContent).toContain("无法识别此模型的原生协议");
  },
);

async function typeModel(input: HTMLInputElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(
      HTMLInputElement.prototype,
      "value",
    )!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
async function press(input: HTMLInputElement, key: string) {
  await act(async () =>
    input.dispatchEvent(
      new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }),
    ),
  );
}

it("opens the full model list with a preselected value and reopens it after choosing another model", async () => {
  const models = ["grok-4.5", "grok-4.1-fast", "grok-code-fast"];
  mocks.testService.mockResolvedValue({
    service_id: service.id,
    protocol: "openai.chat",
    model: models[1],
    stream: true,
    ok: true,
    status_code: 200,
    duration_ms: 100,
    output: "OK",
  });
  await act(async () =>
    root.render(
      <ServiceTestDialog service={{ ...service, models }} onClose={() => {}} />,
    ),
  );
  const input = modelInput();
  expect(input.value).toBe(models[0]);
  expect(document.querySelector("datalist")).toBeNull();
  await act(async () => input.click());
  expect(modelOptions().map((item) => item.title)).toEqual(models);
  expect(modelOptions()[0].getAttribute("aria-selected")).toBe("true");
  await act(async () => modelOptions()[1].click());
  expect(input.value).toBe(models[1]);
  expect(input.getAttribute("aria-expanded")).toBe("false");
  await act(async () =>
    document
      .querySelector<HTMLButtonElement>('button[aria-label="测试模型"]')!
      .click(),
  );
  expect(modelOptions().map((item) => item.title)).toEqual(models);
  await press(input, "Escape");
  await act(async () => button("开始测试").click());
  expect(mocks.testService).toHaveBeenCalledWith(
    service.id,
    {
      protocol: "openai.chat",
      model: models[1],
      stream: true,
    },
    expect.any(String),
  );
});

it("filters only while typing, preserves custom IDs, and clears the filter when reopened", async () => {
  await act(async () =>
    root.render(
      <ServiceTestDialog
        service={{ ...service, models: ["alpha", "beta"] }}
        onClose={() => {}}
      />,
    ),
  );
  const input = modelInput();
  await typeModel(input, "BETA");
  expect(modelOptions().map((item) => item.title)).toEqual(["beta"]);
  await press(input, "Escape");
  await act(async () => input.click());
  expect(modelOptions().map((item) => item.title)).toEqual(["alpha", "beta"]);
  expect(input.value).toBe("BETA");
  await typeModel(input, "custom-model");
  expect(modelOptions()).toHaveLength(0);
  expect(document.body.textContent).toContain(
    "没有匹配的模型，可直接使用输入的模型 ID。",
  );
  await press(input, "Enter");
  expect(input.value).toBe("custom-model");
  expect(input.getAttribute("aria-expanded")).toBe("false");
  await act(async () => button("开始测试").click());
  expect(mocks.testService).toHaveBeenCalledWith(
    service.id,
    {
      protocol: "openai.chat",
      model: "custom-model",
      stream: true,
    },
    expect.any(String),
  );
});

it.each([0, 1, 2])(
  "allows native model-list scrolling with wheel delta mode %i while keeping the background locked",
  async (deltaMode) => {
    await act(async () =>
      root.render(
        <ServiceTestDialog
          service={{
            ...service,
            models: Array.from({ length: 100 }, (_, i) => `model-${i}`),
          }}
          onClose={() => {}}
        />,
      ),
    );
    await act(async () => modelInput().click());
    const list = document.querySelector<HTMLElement>(
      '[role="listbox"][aria-label="测试模型"]',
    )!;
    // Portaled options sit outside the dialog's DOM scroll-lock boundary.
    expect(
      document.querySelector('[data-slot="dialog-content"]')!.contains(list),
    ).toBe(false);
    list.style.overflowY = "auto";
    Object.defineProperties(list, {
      clientHeight: { value: 256, configurable: true },
      scrollHeight: { value: 3200, configurable: true },
    });
    const wheel = () =>
      new WheelEvent("wheel", {
        bubbles: true,
        cancelable: true,
        deltaY: deltaMode === 0 ? 120 : 3,
        deltaMode,
      });
    const backgroundWheel = wheel();
    document.body.dispatchEvent(backgroundWheel);
    expect(backgroundWheel.defaultPrevented).toBe(true);

    const listWheel = wheel();
    modelOptions()[0].querySelector("span")!.dispatchEvent(listWheel);
    expect(listWheel.defaultPrevented).toBe(false);
    expect(modelInput().value).toBe("model-0");
    expect(modelInput().getAttribute("aria-expanded")).toBe("true");
  },
);

it("allows wheel and touch scrolling in nested settings and model popovers", async () => {
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  await act(async () => button("测试配置").click());
  const settings = document.querySelector<HTMLElement>(
    '[data-slot="popover-content"]',
  )!;
  const input = settings.querySelector<HTMLInputElement>(
    'input[aria-label="测试模型"]',
  )!;
  await act(async () => input.click());

  for (const target of [settings, modelOptions()[0]]) {
    const touch = new Touch({ identifier: 1, target, clientY: 120 });
    for (const event of [
      new WheelEvent("wheel", {
        bubbles: true,
        cancelable: true,
        deltaY: 120,
      }),
      new TouchEvent("touchmove", {
        bubbles: true,
        cancelable: true,
        touches: [touch],
        changedTouches: [touch],
      }),
    ]) {
      target.dispatchEvent(event);
      expect(event.defaultPrevented).toBe(false);
    }
  }
  expect(input.getAttribute("aria-expanded")).toBe("true");
});

it("supports keyboard selection and dismisses the model list without closing the containing dialog", async () => {
  const onClose = vi.fn();
  await act(async () =>
    root.render(
      <ServiceTestDialog
        service={{ ...service, models: ["alpha", "beta", "gamma"] }}
        onClose={onClose}
      />,
    ),
  );
  const input = modelInput();
  await press(input, "ArrowDown");
  await press(input, "ArrowDown");
  expect(
    document.getElementById(input.getAttribute("aria-activedescendant")!)
      ?.title,
  ).toBe("beta");
  expect(input.value).toBe("alpha");
  await press(input, "Enter");
  expect(input.value).toBe("beta");
  await press(input, "ArrowUp");
  await press(input, "Escape");
  expect(input.getAttribute("aria-expanded")).toBe("false");
  expect(onClose).not.toHaveBeenCalled();
  await press(input, "ArrowDown");
  await press(input, "Tab");
  expect(input.getAttribute("aria-expanded")).toBe("false");
  expect(input.value).toBe("beta");
});

it("accepts a manual model without saved models and disables selection while testing", async () => {
  let finish!: (value: unknown) => void;
  mocks.testService.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  await act(async () =>
    root.render(
      <ServiceTestDialog
        service={{ ...service, models: [] }}
        onClose={() => {}}
      />,
    ),
  );
  const input = modelInput();
  expect(button("开始测试").disabled).toBe(true);
  await typeModel(input, "custom-model");
  await act(async () => button("开始测试").click());
  expect(mocks.testService).toHaveBeenCalledWith(
    service.id,
    {
      protocol: "openai.chat",
      model: "custom-model",
      stream: true,
    },
    expect.any(String),
  );
  expect(input.disabled).toBe(true);
  expect(
    document.querySelector<HTMLButtonElement>('button[aria-label="测试模型"]')!
      .disabled,
  ).toBe(true);
  expect(input.getAttribute("aria-expanded")).toBe("false");
  await act(async () =>
    finish({
      service_id: service.id,
      protocol: "openai.chat",
      model: "custom-model",
      stream: true,
      ok: true,
      status_code: 200,
      duration_ms: 100,
      output: "OK",
    }),
  );
});

it("titles an empty result and waits up to five minutes for what a task plugin's provider generates", async () => {
  let finish!: (value: unknown) => void;
  mocks.testService.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  await act(async () =>
    root.render(
      <ServiceTestDialog
        service={{
          ...service,
          kind: "plugin",
          plugin: { key: "alibaba", provider: "task" },
          models: ["qwen-image-2.0"],
          capabilities: [
            { protocol: "openai.responses", mode: "native", streaming: true },
          ],
        }}
        onClose={() => {}}
      />,
    ),
  );
  const results = () =>
    document.querySelector('[data-testid="service-test-results"]')!.textContent;
  expect(results()).toContain("还没有测试结果");
  expect(results()).not.toContain("serviceTest.");
  await act(async () => button("开始测试").click());
  expect(results()).toContain("正在等待生成完成，最长 5 分钟…");
  expect(results()).not.toContain("最长 60 秒");
  await act(async () =>
    finish({
      service_id: service.id,
      protocol: "openai.responses",
      model: "qwen-image-2.0",
      stream: true,
      ok: true,
      status_code: 200,
      duration_ms: 100,
      output: "",
    }),
  );
});

it("cancels a running provider test and returns to an idle state", async () => {
  let reject!: (reason: unknown) => void;
  mocks.testService.mockImplementationOnce(
    () =>
      new Promise((_resolve, rejectPromise) => {
        reject = rejectPromise;
      }),
  );
  mocks.cancelServiceTest.mockResolvedValueOnce(true);
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  await act(async () => button("开始测试").click());
  const testId = mocks.testService.mock.calls[0][2];
  expect(testId).toEqual(expect.any(String));
  await act(async () => button("取消测试").click());
  expect(mocks.cancelServiceTest).toHaveBeenCalledWith(service.id, testId);
  expect(button("正在取消…").disabled).toBe(true);
  expect(document.querySelector('[role="status"]')?.textContent).toContain(
    "正在取消…",
  );
  await act(async () => reject(new Error("service_test_cancelled")));
  const dialog = document.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("测试已取消");
  expect(dialog.textContent).toContain("已停止等待提供商响应。");
  expect(button("重新测试").disabled).toBe(false);
  expect(button("关闭").disabled).toBe(false);
  expect(mocks.notifyError).not.toHaveBeenCalled();
});

it("treats an aborted web request as cancelled", async () => {
  let reject!: (reason: unknown) => void;
  mocks.testService.mockImplementationOnce(
    () =>
      new Promise((_resolve, rejectPromise) => {
        reject = rejectPromise;
      }),
  );
  mocks.cancelServiceTest.mockResolvedValueOnce(true);
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  await act(async () => button("开始测试").click());
  await act(async () => button("取消测试").click());
  await act(async () => reject(new DOMException("Aborted", "AbortError")));
  expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
    "测试已取消",
  );
});

it("localizes duplicate and invalid test requests", async () => {
  mocks.testService.mockRejectedValueOnce(
    new Error("service_test_already_running"),
  );
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  await act(async () => button("开始测试").click());
  expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
    "此提供商已有一个测试在运行。",
  );
  mocks.testService.mockRejectedValueOnce(new Error("service_test_invalid_id"));
  await act(async () => button("重新测试").click());
  expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
    "测试请求的 ID 无效。",
  );
});

it("keeps testing and reports a failed cancellation", async () => {
  mocks.testService.mockImplementationOnce(() => new Promise(() => {}));
  mocks.cancelServiceTest.mockRejectedValueOnce(new Error("offline"));
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  await act(async () => button("开始测试").click());
  await act(async () => {
    button("取消测试").click();
    await Promise.resolve();
  });
  expect(mocks.notifyError).toHaveBeenCalledWith("无法取消测试。");
  expect(button("取消测试").disabled).toBe(false);
});

it("shows header, post-header, first-text and complete timings without treating missing data as zero", async () => {
  mocks.testService.mockResolvedValue({
    service_id: service.id,
    protocol: "openai.chat",
    model: "test-model",
    stream: true,
    ok: true,
    status_code: 200,
    duration_ms: 2665,
    response_headers_ms: 120,
    first_token_ms: 840,
    output: "OK",
  });
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  await act(async () => button("开始测试").click());
  const dialog = document.querySelector('[role="dialog"]')!;
  for (const value of [
    "HTTP 响应0.12 s",
    "首字等待0.72 s",
    "首字总延迟0.84 s",
    "完整耗时2.67 s",
  ]) {
    expect(dialog.textContent).toContain(value);
  }
  await act(async () =>
    document
      .querySelector<HTMLButtonElement>('button[aria-label="耗时说明"]')!
      .click(),
  );
  expect(document.body.textContent).toContain("并非纯网络延迟");
  expect(document.body.textContent).toContain(
    "首字总延迟 = HTTP 响应 + 首字等待",
  );
});

it("keeps missing and non-streaming first-text timings unavailable", async () => {
  mocks.testService.mockResolvedValue({
    service_id: service.id,
    protocol: "openai.chat",
    model: "test-model",
    stream: false,
    ok: true,
    status_code: 200,
    duration_ms: 500,
    response_headers_ms: 100,
    first_token_ms: null,
    output: "OK",
  });
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  await act(async () => button("开始测试").click());
  const dialog = document.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("首字等待—");
  expect(dialog.textContent).toContain("首字总延迟—");
  await act(async () =>
    document
      .querySelector<HTMLButtonElement>('button[aria-label="耗时说明"]')!
      .click(),
  );
  expect(document.body.textContent).toContain("非流式响应无法测量首字延迟");
  mocks.testService.mockResolvedValue({
    service_id: service.id,
    protocol: "openai.chat",
    model: "test-model",
    stream: true,
    ok: false,
    status_code: 0,
    duration_ms: 60000,
    response_headers_ms: null,
    first_token_ms: null,
    output: "",
    error_code: "timeout",
    message: "Timed out",
  });
  await act(async () => button("开始测试").click());
  expect(dialog.textContent).toContain("HTTP 响应—");
  expect(dialog.textContent).toContain("完整耗时60.00 s");
  expect(dialog.textContent).toContain("测试失败");
});

it("contains parser failures within the response, preserves raw text, and allows retry and close", async () => {
  const onClose = vi.fn();
  mocks.failRendering = true;
  mocks.testService.mockResolvedValue({
    service_id: service.id,
    protocol: "openai.chat",
    model: "test-model",
    stream: true,
    ok: true,
    status_code: 200,
    duration_ms: 120,
    output: "**OK**\n<script>bad()</script>",
  });
  await act(async () =>
    root.render(
      <AppErrorBoundary>
        <ServiceTestDialog service={service} onClose={onClose} />
      </AppErrorBoundary>,
    ),
  );
  await act(async () => button("开始测试").click());
  await act(async () => {
    await vi.dynamicImportSettled();
  });
  const dialog = document.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("内容解析失败，已显示原始文本。");
  expect(dialog.querySelector("pre")?.textContent).toBe(
    "**OK**\n<script>bad()</script>",
  );
  expect(dialog.querySelector("script")).toBeNull();
  expect(document.body.textContent).not.toContain("AstrLink 界面遇到问题");
  expect(dialog.textContent).toContain("测试成功");
  expect(button("开始测试").disabled).toBe(false);
  expect(button("关闭").disabled).toBe(false);

  // A later response must get a fresh rendering attempt, not a stuck fallback.
  mocks.failRendering = false;
  mocks.testService.mockResolvedValue({
    service_id: service.id,
    protocol: "openai.chat",
    model: "test-model",
    stream: true,
    ok: true,
    status_code: 200,
    duration_ms: 100,
    output: "**Recovered**",
  });
  await act(async () => button("开始测试").click());
  expect(dialog.querySelector("strong")?.textContent).toBe("Recovered");
  expect(dialog.textContent).not.toContain("内容解析失败");
  await act(async () => button("关闭").click());
  expect(onClose).toHaveBeenCalledOnce();
});

it("shows the failure reason alongside partial output from an interrupted stream", async () => {
  mocks.testService.mockResolvedValue({
    service_id: service.id,
    protocol: "openai.chat",
    model: "test-model",
    stream: true,
    ok: false,
    status_code: 200,
    duration_ms: 100,
    output: "Partial reply",
    error_code: "interrupted",
    message: "Provider response was interrupted.",
  });
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  await act(async () => button("开始测试").click());
  await act(async () => {
    await vi.dynamicImportSettled();
  });
  const dialog = document.querySelector('[role="dialog"]')!;
  expect(dialog.textContent).toContain("Partial reply");
  expect(dialog.textContent).toContain("Provider response was interrupted.");
});

it("lets operators test a specific key in a multi-key pool and shows the tested key badge", async () => {
  const pooled: Service = {
    ...service,
    id: "service_pool",
    name: "OpenAI Pool",
    http: {
      base_url: "https://example.com",
      auth: { scheme: "bearer" },
      key_strategy: "round_robin",
      keys: [
        {
          id: "key_primary",
          label: "Primary",
          enabled: true,
          credential_hint: "…8f2a",
        },
        {
          id: "key_backup",
          label: "Backup",
          enabled: false,
          credential_hint: "…3b1c",
        },
      ],
    },
  };

  // Single-key provider does not render a key selector.
  await act(async () =>
    root.render(<ServiceTestDialog service={service} onClose={() => {}} />),
  );
  expect(document.querySelector('button[aria-label="测试密钥"]')).toBeNull();

  // Multi-key provider with initialKeyId pre-selects that key and sends key_id.
  mocks.testService.mockResolvedValueOnce({
    service_id: pooled.id,
    key_id: "key_backup",
    protocol: "openai.chat",
    model: "test-model",
    stream: true,
    ok: true,
    status_code: 200,
    duration_ms: 85,
    output: "OK from backup",
  });
  await act(async () =>
    root.render(
      <ServiceTestDialog
        initialKeyId="key_backup"
        service={pooled}
        onClose={() => {}}
      />,
    ),
  );

  const keyTrigger = document.querySelector<HTMLButtonElement>(
    'button[aria-label="测试密钥"]',
  )!;
  expect(keyTrigger).not.toBeNull();
  expect(keyTrigger.textContent).toContain("Backup (…3b1c)");
  expect(keyTrigger.textContent).toContain("已停用");

  await act(async () => button("开始测试").click());
  expect(mocks.testService).toHaveBeenLastCalledWith(
    pooled.id,
    expect.objectContaining({
      protocol: "openai.chat",
      model: "test-model",
      key_id: "key_backup",
    }),
    expect.any(String),
  );
  expect(
    document.querySelector('[data-testid="service-test-key-badge"]')
      ?.textContent,
  ).toContain("Backup (…3b1c)");

  // Switch back to auto strategy via Select and verify key_id is omitted.
  mocks.testService.mockResolvedValueOnce({
    service_id: pooled.id,
    key_id: "key_primary",
    protocol: "openai.chat",
    model: "test-model",
    stream: true,
    ok: true,
    status_code: 200,
    duration_ms: 60,
    output: "OK from auto",
  });
  await act(async () => keyTrigger.click());
  const autoOption = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ].find((item) => item.textContent?.includes("自动按策略选择"))!;
  await act(async () => autoOption.click());
  await settleClosedLayer();

  await act(async () => button("开始测试").click());
  const lastInput = mocks.testService.mock.calls.at(-1)?.[1] as Record<
    string,
    unknown
  >;
  expect(lastInput.key_id).toBeUndefined();
  expect(
    document.querySelector('[data-testid="service-test-key-badge"]')
      ?.textContent,
  ).toContain("Primary (…8f2a)");
});

it("preserves manual key selection across service refreshes and falls back to auto when removed", async () => {
  const basePooled: Service = {
    ...service,
    id: "service_pool_refresh",
    name: "OpenAI Pool",
    http: {
      base_url: "https://example.com",
      auth: { scheme: "bearer" },
      key_strategy: "priority",
      keys: [
        {
          id: "key_primary",
          label: "Primary",
          enabled: true,
          credential_hint: "…8f2a",
        },
        {
          id: "key_backup",
          label: "Backup",
          enabled: true,
          credential_hint: "…3b1c",
        },
      ],
    },
  };

  await act(async () =>
    root.render(<ServiceTestDialog service={basePooled} onClose={() => {}} />),
  );

  // Manually pick key_backup.
  const trigger = document.querySelector<HTMLButtonElement>(
    'button[aria-label="测试密钥"]',
  )!;
  await act(async () => trigger.click());
  const backupOption = [
    ...document.querySelectorAll<HTMLElement>('[role="option"]'),
  ].find((item) => item.textContent?.includes("Backup (…3b1c)"))!;
  await act(async () => backupOption.click());
  await settleClosedLayer();
  expect(trigger.textContent).toContain("Backup (…3b1c)");

  // Re-render with refreshed service.http.keys where key_backup still exists.
  const refreshedSameKey: Service = {
    ...basePooled,
    http: {
      ...basePooled.http!,
      keys: basePooled.http!.keys!.map((item) =>
        item.id === "key_backup" ? { ...item, label: "Backup Renamed" } : item,
      ),
    },
  };
  await act(async () =>
    root.render(
      <ServiceTestDialog service={refreshedSameKey} onClose={() => {}} />,
    ),
  );
  expect(trigger.textContent).toContain("Backup Renamed (…3b1c)");

  // Re-render with key_backup removed -> falls back to auto immediately.
  const refreshedRemoved: Service = {
    ...basePooled,
    http: {
      ...basePooled.http!,
      keys: [basePooled.http!.keys![0]],
    },
  };
  await act(async () =>
    root.render(
      <ServiceTestDialog service={refreshedRemoved} onClose={() => {}} />,
    ),
  );
  expect(trigger.textContent).toContain("自动按策略选择");

  mocks.testService.mockResolvedValueOnce({
    service_id: refreshedRemoved.id,
    key_id: "key_primary",
    protocol: "openai.chat",
    model: "test-model",
    stream: true,
    ok: true,
    status_code: 200,
    duration_ms: 40,
    output: "OK",
  });
  await act(async () => button("开始测试").click());
  const lastInput = mocks.testService.mock.calls.at(-1)?.[1] as Record<
    string,
    unknown
  >;
  expect(lastInput.key_id).toBeUndefined();
});

it("forwards selected key_id in batch model test and shows key badge in row details", async () => {
  const pooled: Service = {
    ...service,
    id: "service_pool_batch",
    name: "OpenAI Pool",
    models: ["gpt-4o", "gpt-4.1"],
    http: {
      base_url: "https://example.com",
      auth: { scheme: "bearer" },
      key_strategy: "priority",
      keys: [
        {
          id: "key_primary",
          label: "Primary",
          enabled: true,
          credential_hint: "…8f2a",
        },
        {
          id: "key_backup",
          label: "Backup",
          enabled: true,
          credential_hint: "…3b1c",
        },
      ],
    },
  };

  mocks.testService.mockImplementation(async (_serviceId, input) => ({
    service_id: pooled.id,
    key_id: input.key_id ?? "key_primary",
    protocol: input.protocol,
    model: input.model,
    stream: input.stream,
    ok: true,
    status_code: 200,
    duration_ms: 75,
    output: `OK ${input.model}`,
  }));

  await act(async () =>
    root.render(
      <ServiceTestDialog
        initialKeyId="key_backup"
        service={pooled}
        onClose={() => {}}
      />,
    ),
  );

  // Switch to batch mode.
  const batchToggle = [
    ...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'),
  ].find((item) => item.textContent === "批量模型")!;
  await act(async () => batchToggle.click());

  const startBatchBtn = [
    ...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'),
  ].find((item) => item.textContent === "测试 2 个模型")!;
  await act(async () => {
    startBatchBtn.click();
    await Promise.resolve();
  });

  expect(mocks.testService).toHaveBeenCalledWith(
    pooled.id,
    expect.objectContaining({ model: "gpt-4o", key_id: "key_backup" }),
    expect.any(String),
  );
  expect(mocks.testService).toHaveBeenCalledWith(
    pooled.id,
    expect.objectContaining({ model: "gpt-4.1", key_id: "key_backup" }),
    expect.any(String),
  );

  // Open row detail view for gpt-4o and check the tested key badge.
  const detailsBtn = document.querySelector<HTMLButtonElement>(
    'button[aria-label="查看 gpt-4o 的测试响应"]',
  )!;
  await act(async () => detailsBtn.click());
  const batchRoot = document.querySelector(
    '[data-testid="batch-model-tests"]',
  )!;
  expect(
    batchRoot.querySelector('[data-testid="service-test-key-badge"]')
      ?.textContent,
  ).toContain("Backup (…3b1c)");
});
