// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridgeMocks = vi.hoisted(() => ({
  saveTextFile: vi.fn(),
}));
const notifyMocks = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
}));

vi.mock("./bridge", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./bridge")>()),
  saveTextFile: bridgeMocks.saveTextFile,
}));
vi.mock("./notify", () => ({ notify: notifyMocks }));

import {
  AUDIT_PART_DEFER_CHARS,
  AuditPartSection,
  AuditResultSection,
  AuditWireView,
  HTTPMetaSection,
} from "./AuditReviewer";
import type { CopyFeedback } from "./copy-feedback";
import type {
  AuditContentPart,
  AuditHTTPMeta,
  AuditWithheldPart,
} from "./request-record-model";

const noopFeedback: CopyFeedback = {
  activeKey: null,
  state: "idle",
  copy: () => undefined,
};

describe("AuditReviewer sections", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    (
      globalThis as typeof globalThis & {
        IS_REACT_ACT_ENVIRONMENT?: boolean;
      }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    container.remove();
  });

  it("defaults the client result to merged output and keeps raw capture accessible", async () => {
    const content =
      'data: {"type":"response.output_text.delta","delta":"Readable reply"}\n\n';
    await act(async () => {
      root.render(
        <AuditResultSection
          part={{
            content,
            media_type: "text/event-stream",
            captured_bytes: content.length,
            truncated: false,
          }}
        />,
      );
    });
    expect(
      container.querySelector('[data-testid="audit-result-preview"]')
        ?.textContent,
    ).toContain("Readable reply");
    expect(container.textContent).not.toContain("response.output_text.delta");
    expect(container.querySelector('[data-testid="audit-raw"]')).toBeNull();
    const raw = [...container.querySelectorAll("button")].find(
      (button) => button.textContent === "原文",
    );
    expect(raw).toBeDefined();
    await act(async () => raw!.click());
    expect(
      container.querySelector('[data-testid="audit-raw"] pre')?.textContent,
    ).toBe(content);
  });

  it("lays the client response out as a JSON tree or stream events beside the original", async () => {
    const json = '{"choices":[{"message":{"content":"Tree reply"}}]}';
    const viewButton = (label: string) =>
      [...container.querySelectorAll("button")].find(
        (button) => button.textContent === label,
      );
    await act(async () => {
      root.render(
        <AuditResultSection
          part={{
            content: json,
            media_type: "application/json",
            captured_bytes: json.length,
            truncated: false,
          }}
        />,
      );
    });
    await act(async () => viewButton("格式化")!.click());
    const tree = container.querySelector('[data-testid="json-tree"]');
    expect(tree?.textContent).toContain('"content": "Tree reply"');
    expect(container.querySelector('[data-testid="audit-raw"]')).toBeNull();

    const stream =
      'data: {"type":"response.output_text.delta","delta":"Event reply"}\n\n';
    await act(async () => {
      root.render(
        <AuditResultSection
          key="stream"
          part={{
            content: stream,
            media_type: "text/event-stream",
            captured_bytes: stream.length,
            truncated: false,
          }}
        />,
      );
    });
    await act(async () => viewButton("格式化")!.click());
    await vi.waitFor(() =>
      expect(
        container.querySelector('[data-testid="audit-event"]')?.textContent,
      ).toContain("Event reply"),
    );
  });

  it.each([
    "Upstream rejected this request",
    "<html><body>Bad Gateway</body></html>",
  ])(
    "shows non-SSE error bytes instead of an empty event list: %s",
    async (content) => {
      const onResult = vi.fn();
      await act(async () => {
        root.render(
          <AuditWireView
            mode="structured"
            find={{
              query: content.includes("Gateway") ? "Gateway" : "rejected",
              active: 0,
              seq: 0,
              onResult,
            }}
            part={{
              content,
              media_type: "text/event-stream",
              captured_bytes: content.length,
              truncated: false,
            }}
          />,
        );
      });
      expect(
        container.querySelector('[data-testid="audit-raw"] pre')?.textContent,
      ).toBe(content);
      expect(container.textContent).not.toContain("没有可解析的事件");
      expect(container.textContent).not.toContain("末尾事件不完整");
      expect(
        container.querySelector('mark[data-find-active="true"]'),
      ).not.toBeNull();
      expect(onResult).toHaveBeenLastCalledWith({ count: 1, capped: false });
    },
  );

  it.each(["text/event-stream", "application/json"])(
    "opens a stream event as the JSON tree and finds into it with %s",
    async (mediaType) => {
      const stream = [
        'event: response.created\ndata: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}',
        'event: response.output_text.delta\ndata: {"type":"response.output_text.delta","delta":"needle here"}',
      ]
        .map((event) => `${event}\n\n`)
        .join("");
      const part: AuditContentPart = {
        content: stream,
        media_type: mediaType,
        captured_bytes: stream.length,
        truncated: false,
      };
      await act(async () => {
        root.render(<AuditWireView mode="structured" part={part} />);
      });
      await vi.waitFor(() =>
        expect(
          container.querySelectorAll('[data-testid="audit-event"]'),
        ).toHaveLength(2),
      );
      // Closed events build nothing; opening one lays its data out as a tree.
      expect(container.querySelector('[data-testid="json-tree"]')).toBeNull();
      const first = container.querySelector<HTMLDetailsElement>(
        '[data-testid="audit-event"]',
      )!;
      await act(async () => {
        first.open = true;
        first.dispatchEvent(new Event("toggle"));
      });
      expect(
        first.querySelector('[data-testid="json-tree"]')?.textContent,
      ).toContain('"status": "in_progress"');

      const onResult = vi.fn();
      await act(async () => {
        root.render(
          <AuditWireView
            find={{ query: "needle", active: 0, seq: 1, onResult }}
            mode="structured"
            part={part}
          />,
        );
      });
      expect(onResult).toHaveBeenLastCalledWith({ count: 1, capped: false });
      const mark = container.querySelector('mark[data-find-active="true"]');
      expect(mark?.textContent).toBe("needle");
      expect(mark?.closest('[data-testid="json-tree"]')).not.toBeNull();
    },
  );

  it("shows an empty-output explanation for lifecycle-only streams", async () => {
    const content =
      'data: {"type":"response.created","response":{"output":[]}}\n\n';
    await act(async () => {
      root.render(
        <AuditResultSection
          part={{
            content,
            media_type: "text/event-stream",
            captured_bytes: content.length,
            truncated: false,
          }}
        />,
      );
    });
    expect(container.textContent).toContain("未捕获到回复或工具调用");
    expect(container.querySelector('[data-testid="audit-raw"]')).toBeNull();
  });

  it("bounds large reconstructed replies and lets the reader load the remainder", async () => {
    const content = `${"a".repeat(64 * 1024)}tail-of-reply`;
    await act(async () => {
      root.render(
        <AuditResultSection
          part={{
            content,
            media_type: "text/plain",
            captured_bytes: content.length,
            truncated: false,
          }}
        />,
      );
    });
    const preview = () =>
      container.querySelector('[data-testid="audit-result-preview"]');
    expect(preview()?.textContent).not.toContain("tail-of-reply");
    const next = [...container.querySelectorAll("button")].find(
      (button) => button.textContent === "加载下一段",
    );
    await act(async () => next!.click());
    expect(preview()?.textContent).toContain("tail-of-reply");
  });

  it("ignores an obsolete multi-batch parse when selecting another response", async () => {
    const content =
      'data: {"type":"response.output_text.delta","delta":"old"}\n\n'.repeat(
        1200,
      );
    await act(async () => {
      root.render(
        <AuditResultSection
          part={{
            content,
            media_type: "text/event-stream",
            captured_bytes: content.length,
            truncated: false,
          }}
        />,
      );
    });
    await act(async () => {
      root.render(
        <AuditResultSection
          part={{
            content: "New response",
            media_type: "text/plain",
            captured_bytes: 12,
            truncated: false,
          }}
        />,
      );
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(
      container.querySelector('[data-testid="audit-result-preview"]')
        ?.textContent,
    ).toBe("New response");
  });

  it("shows an 85KB stream as raw text by default and parses events only when the tab is opened", async () => {
    const delta = "readable-output-".repeat(12);
    const eventCount = 460;
    const stream = Array.from(
      { length: eventCount },
      (_, index) =>
        `event: response.output_text.delta\ndata: ${JSON.stringify({
          type: "response.output_text.delta",
          delta: `${index}:${delta}`,
        })}\n\n`,
    ).join("");
    expect(stream.length).toBeGreaterThan(85 * 1024);
    const part: AuditContentPart = {
      media_type: "text/event-stream",
      content: stream,
      truncated: false,
      captured_bytes: stream.length,
    };

    await act(async () => {
      root.render(
        <AuditPartSection
          copyFeedback={noopFeedback}
          part={part}
          protocol="openai.responses"
          sectionKey="response-content"
          title="响应内容"
        />,
      );
      await Promise.resolve();
    });

    // Raw is the default view; nothing is parsed yet.
    expect(container.querySelector('[data-testid="audit-raw"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="audit-event"]')).toBeNull();
    const rawText =
      container.querySelector('[data-testid="audit-raw"] pre')?.textContent ??
      "";
    expect(rawText.startsWith("event: response.output_text.delta")).toBe(true);

    const eventsTab = [...container.querySelectorAll("button")].find(
      (button) => button.textContent === "格式化",
    );
    expect(eventsTab).toBeDefined();
    await act(async () => {
      (eventsTab as HTMLButtonElement).dispatchEvent(
        new MouseEvent("mousedown", { bubbles: true, button: 0 }),
      );
    });
    // Incremental parsing yields between batches.
    for (let round = 0; round < 20; round += 1) {
      // eslint-disable-next-line no-await-in-loop
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
      if (container.querySelectorAll('[data-testid="audit-event"]').length > 0)
        break;
    }
    expect(
      container.querySelectorAll('[data-testid="audit-event"]'),
    ).toHaveLength(300);
    const loadMore = [...container.querySelectorAll("button")].find((button) =>
      button.textContent?.includes("再显示 160 个事件"),
    );
    await act(async () => (loadMore as HTMLButtonElement).click());
    expect(
      container.querySelectorAll('[data-testid="audit-event"]'),
    ).toHaveLength(eventCount);
  });

  it("highlights privacy placeholders without marking originals", async () => {
    const copied: string[] = [];
    const copyFeedback: CopyFeedback = {
      activeKey: null,
      state: "idle",
      copy: (_key, text) => {
        copied.push(typeof text === "string" ? text : "<pending>");
      },
    };
    const part: AuditContentPart = {
      media_type: "application/json",
      content: `{"input":"alice@example.com <PRIVATE_EMAIL_aaaaaaaaaaaaaaaa>"}`,
      truncated: false,
      captured_bytes: 64,
    };
    await act(async () => {
      root.render(
        <AuditPartSection
          copyFeedback={copyFeedback}
          part={part}
          protocol="openai.responses"
          sectionKey="upstream-request"
          title="脱敏后请求"
        />,
      );
      await Promise.resolve();
    });

    const marks = [
      ...container.querySelectorAll('[data-testid="privacy-mark"]'),
    ];
    expect(marks).toHaveLength(1);
    expect(marks[0]?.textContent).toBe("<PRIVATE_EMAIL_aaaaaaaaaaaaaaaa>");
    expect(marks[0]?.getAttribute("data-kind")).toBe("email");
    expect(
      marks[0]?.closest('[data-testid="json-tree"]')?.textContent,
    ).toContain("alice@example.com");
    expect(marks[0]?.textContent).not.toContain("alice@");

    const copyButton = [...container.querySelectorAll("button")].find(
      (button) => button.textContent?.includes("复制"),
    );
    expect(copyButton).toBeDefined();
    await act(async () => {
      (copyButton as HTMLButtonElement).click();
    });
    expect(copied[0]).toBe(part.content);
    expect(copied[0]).not.toContain("<mark");
  });

  it("holds a large body back, then pages its raw content in 256KB segments", async () => {
    const content = "y".repeat(300 * 1024);
    const part: AuditContentPart = {
      media_type: "text/plain",
      content,
      truncated: false,
      captured_bytes: content.length,
    };
    await act(async () => {
      root.render(
        <AuditPartSection
          copyFeedback={noopFeedback}
          part={part}
          protocol="openai.responses"
          sectionKey="response-content"
          title="响应内容"
        />,
      );
      await Promise.resolve();
    });

    // The size and type show at once; the text waits for a click.
    expect(container.textContent).toContain("300.0 KB");
    expect(
      container.querySelector('[data-slot="audit-part-deferred"]')?.textContent,
    ).toContain("正文较大");
    expect(container.querySelector('[data-testid="audit-raw"]')).toBeNull();

    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('[data-testid="audit-part-show"]')!
        .click(),
    );
    expect(
      container.querySelector('[data-slot="audit-part-deferred"]'),
    ).toBeNull();
    expect(
      container.querySelectorAll('[data-testid="audit-raw-segment"]'),
    ).toHaveLength(1);
    const loadNext = [...container.querySelectorAll("button")].find(
      (button) => button.textContent === "加载下一段",
    );
    await act(async () => (loadNext as HTMLButtonElement).click());
    expect(
      container.querySelectorAll('[data-testid="audit-raw-segment"]'),
    ).toHaveLength(2);
  });

  it("starts another large body folded again but keeps a re-read of the same one open", async () => {
    const large = (fill: string): AuditContentPart => {
      const content = `{"input":"${fill.repeat(AUDIT_PART_DEFER_CHARS)}"}`;
      return {
        media_type: "application/json",
        content,
        truncated: false,
        captured_bytes: content.length,
      };
    };
    const render = async (part: AuditContentPart) =>
      act(async () => {
        root.render(
          <AuditPartSection
            copyFeedback={noopFeedback}
            part={part}
            protocol="openai.responses"
            sectionKey="request-body"
            title="请求体"
          />,
        );
      });
    const deferred = () =>
      container.querySelector('[data-slot="audit-part-deferred"]');

    const first = large("a");
    await render(first);
    expect(deferred()).not.toBeNull();
    expect(container.querySelector('[data-testid="json-tree"]')).toBeNull();
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('[data-testid="audit-part-show"]')!
        .click(),
    );
    expect(deferred()).toBeNull();

    // A fresh read of the same text, as after a poll, stays shown.
    await render({ ...first, content: `${first.content}` });
    expect(deferred()).toBeNull();
    // Another call's body is held back again.
    await render(large("b"));
    expect(deferred()).not.toBeNull();
  });

  it("renders a body under the limit at once", async () => {
    const content = JSON.stringify({ input: "x".repeat(1024) });
    await act(async () => {
      root.render(
        <AuditPartSection
          copyFeedback={noopFeedback}
          part={{
            media_type: "application/json",
            content,
            truncated: false,
            captured_bytes: content.length,
          }}
          protocol="openai.responses"
          sectionKey="request-body"
          title="请求体"
        />,
      );
    });
    expect(
      container.querySelector('[data-slot="audit-part-deferred"]'),
    ).toBeNull();
    expect(container.querySelector('[data-testid="json-tree"]')).not.toBeNull();
  });

  it("downloads a body as a file named for the call and its kind", async () => {
    bridgeMocks.saveTextFile.mockReset();
    notifyMocks.success.mockReset();
    notifyMocks.error.mockReset();
    bridgeMocks.saveTextFile.mockResolvedValue("/tmp/req_1-request-body.json");
    const json = `{"input":"${"z".repeat(AUDIT_PART_DEFER_CHARS)}"}`;
    const render = async (part: AuditContentPart) =>
      act(async () => {
        root.render(
          <AuditPartSection
            copyFeedback={noopFeedback}
            fileName="astrlink-req_1-request-body"
            part={part}
            protocol="openai.responses"
            sectionKey="request-body"
            title="请求体"
          />,
        );
      });
    await render({
      media_type: "application/json",
      content: json,
      truncated: false,
      captured_bytes: json.length,
    });

    // A held-back body offers it once, beside the show action; the header
    // takes it over when the body shows.
    const downloads = () =>
      [...container.querySelectorAll("button")].filter(
        (button) => button.textContent === "下载",
      );
    expect(downloads()).toHaveLength(1);
    expect(
      container.querySelector('[data-testid="audit-part-download"]'),
    ).toBeNull();
    await act(async () => downloads()[0]!.click());
    expect(bridgeMocks.saveTextFile).toHaveBeenCalledWith(
      "astrlink-req_1-request-body.json",
      json,
    );
    expect(notifyMocks.success).toHaveBeenCalledWith(
      "已导出 /tmp/req_1-request-body.json",
    );
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('[data-testid="audit-part-show"]')!
        .click(),
    );
    expect(downloads()).toHaveLength(1);
    expect(
      container.querySelector('[data-testid="audit-part-download"]'),
    ).not.toBeNull();

    // Text that is not JSON saves as text; a failed save says so.
    bridgeMocks.saveTextFile.mockRejectedValueOnce(new Error("denied"));
    await render({
      media_type: "text/event-stream",
      content: "data: {}\n\n",
      truncated: false,
      captured_bytes: 10,
    });
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>(
          '[data-testid="audit-part-download"]',
        )!
        .click(),
    );
    expect(bridgeMocks.saveTextFile).toHaveBeenLastCalledWith(
      "astrlink-req_1-request-body.txt",
      "data: {}\n\n",
    );
    expect(notifyMocks.error).toHaveBeenCalledWith("导出失败");
  });

  it("parses a large truncated JSON body in slices into a folded tree", async () => {
    const prompt = `${"long prompt ".repeat(40_000)}prompt-tail`;
    const content = JSON.stringify({
      model: "gpt-4.1",
      input: [{ role: "user", content: prompt }],
      metadata: { note: "cut-before-this" },
    }).slice(0, -30);
    const part: AuditContentPart = {
      media_type: "application/json",
      content,
      truncated: true,
      captured_bytes: content.length,
    };
    await act(async () => {
      root.render(<AuditWireView mode="structured" part={part} />);
    });
    // Past the one-shot size the parse runs in slices off the render.
    for (let round = 0; round < 50; round += 1) {
      // eslint-disable-next-line no-await-in-loop
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
      if (container.querySelector('[data-testid="json-tree"]')) break;
    }
    const tree = container.querySelector('[data-testid="json-tree"]');
    expect(tree?.textContent).toContain('"model": "gpt-4.1"');
    expect(tree?.textContent).toContain(
      `${prompt.length.toLocaleString()} 字符`,
    );
    expect(tree?.textContent).not.toContain("prompt-tail");
    expect(tree?.textContent).toContain("此处截断");
    expect(container.querySelector('[data-testid="audit-raw"]')).toBeNull();
  });

  it("falls back to the original text for malformed JSON", async () => {
    const content = '{"model": "gpt-4.1",, "input": []}';
    const part: AuditContentPart = {
      media_type: "application/json",
      content,
      truncated: false,
      captured_bytes: content.length,
    };
    await act(async () => {
      root.render(<AuditWireView mode="structured" part={part} />);
    });
    expect(container.textContent).toContain("JSON 无效");
    expect(container.querySelector('[data-testid="json-tree"]')).toBeNull();
    expect(
      container.querySelector('[data-testid="audit-raw"] pre')?.textContent,
    ).toBe(content);
  });

  it("renders redacted headers distinctly and reports missing capture", async () => {
    const meta: AuditHTTPMeta = {
      method: "POST",
      url: "/v1/responses?stream=true",
      http_version: "HTTP/1.1",
      request_headers: [
        {
          name: "authorization",
          value: "Bearer <redacted:51 chars>",
          redacted: true,
        },
        { name: "content-type", value: "application/json", redacted: false },
      ],
      response_status: 200,
      response_headers: [
        { name: "x-request-id", value: "req_1", redacted: false },
      ],
    };
    await act(async () => {
      root.render(<HTTPMetaSection copyFeedback={noopFeedback} meta={meta} />);
      await Promise.resolve();
    });

    expect(container.textContent).toContain("POST /v1/responses?stream=true");
    expect(container.textContent).toContain("Bearer <redacted:51 chars>");
    expect(container.querySelector('[data-redacted="true"]')).not.toBeNull();
    expect(container.textContent).toContain("x-request-id");

    await act(async () => {
      root.render(<HTTPMetaSection copyFeedback={noopFeedback} meta={null} />);
      await Promise.resolve();
    });
    expect(container.textContent).toContain("此记录未捕获 HTTP 元数据");
  });

  it("marks a raw-locked part and offers the unlock", async () => {
    const onUnlock = vi.fn();
    const withheld: AuditWithheldPart = {
      reason: "raw_locked",
      raw_available: true,
      media_type: "application/json",
      truncated: false,
      captured_bytes: 64,
    };
    await act(async () => {
      root.render(
        <AuditPartSection
          copyFeedback={noopFeedback}
          onUnlock={onUnlock}
          part={null}
          protocol="openai.responses"
          sectionKey="request-body"
          title="客户端请求"
          withheld={withheld}
        />,
      );
    });

    const body = container.querySelector('[data-slot="audit-part-withheld"]');
    expect(body?.textContent).toContain("已锁定");
    expect(body?.textContent).toContain(
      "原文已封存，输入原文口令解锁后才能查看。",
    );
    const unlock = [...container.querySelectorAll("button")].find(
      (candidate) => candidate.textContent?.trim() === "解锁",
    );
    await act(async () => unlock?.click());
    expect(onUnlock).toHaveBeenCalledOnce();
  });

  it("tells a withheld part apart from one that was never captured", async () => {
    await act(async () => {
      root.render(
        <AuditPartSection
          copyFeedback={noopFeedback}
          onUnlock={() => undefined}
          part={null}
          protocol="openai.responses"
          sectionKey="request-body"
          title="客户端请求"
          withheld={{
            reason: "privacy_redacted",
            raw_available: false,
            media_type: "application/json",
            truncated: false,
            captured_bytes: 64,
          }}
        />,
      );
    });
    const body = container.querySelector('[data-slot="audit-part-withheld"]');
    expect(body?.textContent).toContain("此部分已捕获，当前视图不显示。");
    expect(body?.textContent).not.toContain("已锁定");
    expect(container.querySelectorAll("button")).toHaveLength(0);

    await act(async () => {
      root.render(
        <AuditPartSection
          copyFeedback={noopFeedback}
          part={null}
          protocol="openai.responses"
          sectionKey="request-body"
          title="客户端请求"
        />,
      );
    });
    expect(
      container.querySelector('[data-slot="audit-part-withheld"]'),
    ).toBeNull();
  });
});
