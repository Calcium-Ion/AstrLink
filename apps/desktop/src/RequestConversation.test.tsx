// @vitest-environment happy-dom

import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const bridgeMocks = vi.hoisted(() => ({
  getRequestConversationContent: vi.fn(),
  getRequestContextTexts: vi.fn(),
}));
vi.mock("./bridge", () => bridgeMocks);

import { AuditDemandContext, type AuditDemand } from "./audit-demand";
import type { CopyFeedback } from "./copy-feedback";
import { settleClosedLayer } from "./lib/test-layer-settle";
import { RequestConversation } from "./RequestConversation";
import {
  emptyTrajectoryFields,
  type AuditContent,
  type RequestRecord,
  type RequestSession,
} from "./request-record-model";
import type { ConversationContentCache } from "./use-conversation-content";

const audit = {
  request_body_captured: true,
  response_content_captured: true,
  request_body_truncated: false,
  response_content_truncated: false,
  upstream_request_body_captured: false,
  upstream_response_content_captured: false,
  upstream_request_body_truncated: false,
  upstream_response_content_truncated: false,
};

function record(overrides: Partial<RequestRecord>): RequestRecord {
  return {
    id: "req_x",
    parent_request_id: null,
    attempt_index: 1,
    child_count: 0,
    started_at: "2026-10-03T01:00:00Z",
    completed_at: "2026-10-03T01:00:10Z",
    status: "succeeded",
    input_protocol: "anthropic.messages",
    requested_model: "claude-fable-5-1",
    streaming: false,
    route_id: null,
    service_id: "service_01",
    local_access_token_id: null,
    http_status: 200,
    latency_ms: 10_000,
    usage: { input_tokens: 1000, output_tokens: 50, total_tokens: 1050 },
    error: null,
    audit,
    privacy_restore: null,
    ...emptyTrajectoryFields,
    session_id: "session_1",
    client_type: "claude_code",
    ...overrides,
  };
}

const calls = [
  record({
    id: "req_1",
    turn_index: 1,
    input_preview: "修这四条",
    started_at: "2026-10-03T01:00:00Z",
    completed_at: "2026-10-03T01:00:10Z",
  }),
  record({
    id: "req_2",
    turn_index: 1,
    started_at: "2026-10-03T01:00:12Z",
    completed_at: "2026-10-03T01:00:20Z",
  }),
  record({
    id: "req_3",
    turn_index: 1,
    started_at: "2026-10-03T01:00:22Z",
    completed_at: "2026-10-03T01:00:30Z",
  }),
  record({
    id: "req_4",
    turn_index: 1,
    started_at: "2026-10-03T01:00:32Z",
    completed_at: "2026-10-03T01:00:40Z",
    streaming: true,
    first_token_ms: 1_200,
    first_answer_ms: 7_300,
  }),
  record({
    id: "req_5",
    turn_index: 2,
    input_preview: "再确认一下",
    started_at: "2026-10-03T01:05:00Z",
    completed_at: "2026-10-03T01:05:08Z",
  }),
];

const session: RequestSession = {
  id: "session_1",
  title: "修这四条",
  started_at: calls[0]!.started_at,
  last_started_at: calls[4]!.started_at,
  completed_at: calls[4]!.completed_at,
  duration_ms: 46_000,
  running_since: null,
  active_request_starts: [],
  turn_count: 2,
  call_count: 5,
  status: "succeeded",
  requested_model: "claude-fable-5-1",
  input_protocol: "anthropic.messages",
  service_id: "service_01",
  local_access_token_id: null,
  client_type: "claude_code",
};

function part(content: unknown) {
  return {
    media_type: "application/json",
    content: JSON.stringify(content),
    truncated: false,
    captured_bytes: 100,
  };
}

function anthropicRequest(
  user: string,
  results: Array<{ id: string; text: string; isError?: boolean }> = [],
) {
  return {
    messages: [
      { role: "user", content: user },
      ...(results.length
        ? [
            { role: "assistant", content: [] },
            {
              role: "user",
              content: results.map((result) => ({
                type: "tool_result",
                tool_use_id: result.id,
                content: result.text,
                is_error: result.isError ?? false,
              })),
            },
          ]
        : []),
    ],
  };
}

function anthropicResponse(blocks: unknown[]) {
  return { type: "message", role: "assistant", content: blocks };
}

const contents: Record<string, AuditContent> = {
  req_1: content(
    "req_1",
    anthropicRequest("修这四条 <system-reminder>tick</system-reminder>"),
    anthropicResponse([
      { type: "text", text: "先看一下现状" },
      { type: "tool_use", id: "t1", name: "Read", input: { path: "a.ts" } },
    ]),
  ),
  req_2: content(
    "req_2",
    anthropicRequest("修这四条", [{ id: "t1", text: "file a" }]),
    anthropicResponse([
      { type: "tool_use", id: "t2", name: "Grep", input: { pattern: "x" } },
    ]),
  ),
  req_3: content(
    "req_3",
    anthropicRequest("修这四条", [{ id: "t2", text: "3 hits" }]),
    anthropicResponse([
      { type: "tool_use", id: "t3", name: "Bash", input: { command: "ls" } },
    ]),
  ),
  req_4: content(
    "req_4",
    anthropicRequest("修这四条", [
      { id: "t3", text: "Exit code 1\nTraceback", isError: true },
    ]),
    anthropicResponse([
      { type: "thinking", thinking: "最后核对一遍。" },
      { type: "text", text: "修完了，**两条**已提交。" },
    ]),
  ),
  req_5: content(
    "req_5",
    anthropicRequest("再确认一下"),
    anthropicResponse([
      { type: "thinking", thinking: "用户要确认改动是否都在。" },
      { type: "text", text: "都在。" },
    ]),
  ),
};

function content(
  requestId: string,
  request: unknown,
  response: unknown,
): AuditContent {
  return {
    request_id: requestId,
    request_body: part(request),
    response_content: part(response),
    upstream_request_body: null,
    upstream_response_content: null,
    http_meta: null,
    upstream_http_meta: null,
    withheld: {},
  } as unknown as AuditContent;
}

const copyFeedback: CopyFeedback = {
  activeKey: null,
  state: "idle",
  copy: vi.fn(),
} as unknown as CopyFeedback;

let container: HTMLDivElement;
let root: Root;

async function flush(times = 4) {
  for (let index = 0; index < times; index += 1) {
    await act(async () => await Promise.resolve());
  }
}

function render(
  overrides: Partial<Parameters<typeof RequestConversation>[0]> = {},
  demand: AuditDemand | null = null,
) {
  const onSelectRequest = vi.fn();
  act(() => {
    root.render(
      <AuditDemandContext.Provider value={demand}>
        <RequestConversation
          auditContent={null}
          auditError={null}
          auditLoading={false}
          childrenByRoot={{}}
          copyFeedback={copyFeedback}
          onSelectRequest={onSelectRequest}
          outlineOpen
          rawSealing={null}
          selectedRequestId={null}
          services={{
            service_01: { id: "service_01", name: "Anthropic 订阅" },
          }}
          session={session}
          turns={calls}
          {...overrides}
        />
      </AuditDemandContext.Provider>,
    );
  });
  return { onSelectRequest };
}

/** Older turns start folded; opening one reads every call it holds. */
async function openFirstTurn() {
  await act(async () => {
    container
      .querySelector<HTMLButtonElement>(
        '[data-testid="conversation-process"] button[aria-expanded="false"]',
      )!
      .click();
  });
}

describe("RequestConversation", () => {
  beforeEach(() => {
    (
      globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
    bridgeMocks.getRequestConversationContent.mockReset();
    bridgeMocks.getRequestContextTexts.mockReset();
    bridgeMocks.getRequestConversationContent.mockImplementation(
      async (id: string) => {
        const found = contents[id];
        if (!found) throw new Error(`no content for ${id}`);
        return found;
      },
    );
  });

  afterEach(() => {
    act(() => root.unmount());
    container.remove();
  });

  it("reads the turns, folds the routine calls and opens the tool failure", async () => {
    render();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    // A folded turn reads only its first and last call.
    expect(bridgeMocks.getRequestConversationContent).toHaveBeenCalledTimes(3);
    await openFirstTurn();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("Read ×1 · Grep ×1 · Bash ×1");
    });
    const turns = container.querySelectorAll(
      '[data-testid="conversation-turn"]',
    );
    expect(turns.length).toBe(2);
    // The user text comes from the body with the client's reminder folded.
    const user = turns[0]!.querySelector('[data-testid="conversation-user"]');
    expect(user?.textContent).toContain("修这四条");
    expect(user?.textContent).not.toContain("system-reminder");
    expect(user?.textContent).toContain("客户端附加 1 段系统提示");
    // The process line counts calls and names the tools; the reply is
    // Markdown.
    const process = turns[0]!.querySelector(
      '[data-testid="conversation-process"]',
    );
    expect(process?.textContent).toContain("4 次调用");
    expect(process?.textContent).toContain("Read ×1 · Grep ×1 · Bash ×1");
    // Only the last call streamed, so it alone sets TTFT. Output speed covers
    // all four calls: 200 tokens over 40 s.
    expect(
      process?.querySelector('[data-testid="conversation-ttft"]')?.textContent,
    ).toBe("TTFT 1.2 s");
    expect(
      process?.querySelector('[data-testid="conversation-output-speed"]')
        ?.textContent,
    ).toBe("5.0 tok/s");
    // Markdown rendering loads lazily; the reply arrives rich once it has.
    await vi.waitFor(() => {
      expect(
        turns[0]!.querySelector('[data-testid="conversation-reply"] strong')
          ?.textContent,
      ).toBe("两条");
    });
    // Calls 1–2 fold into a run; call 3 stays open for its failed tool.
    const run = turns[0]!.querySelector('[data-testid="conversation-run"]');
    expect(run?.textContent).toContain("第 1–2 次调用");
    expect(run?.textContent).toContain("Read ×1");
    const tool = turns[0]!.querySelector('[data-testid="conversation-tool"]');
    expect(tool?.textContent).toContain("Bash");
    expect(tool?.textContent).toContain("工具失败");
    expect(tool?.textContent).toContain("Exit code 1");
    expect(
      turns[0]!.querySelector('[data-testid="conversation-narration"]'),
    ).toBeNull();
    // A turn of one call reads like the longer loop: the same process line,
    // with the reply beneath the row of the call that wrote it.
    const single = turns[1]!.querySelector(
      '[data-testid="conversation-process"]',
    );
    expect(single?.textContent).toContain("1 次调用");
    // It called no tools, so the line leaves the count out.
    expect(single?.textContent).not.toContain("工具调用");
    expect(
      single?.querySelector('[data-testid="conversation-ttft"]'),
    ).toBeNull();
    expect(
      single?.querySelector(
        '[data-testid="conversation-call"] [data-testid="conversation-reply"]',
      )?.textContent,
    ).toContain("都在。");
    // Bodies were read once per call, nothing more.
    expect(bridgeMocks.getRequestConversationContent).toHaveBeenCalledTimes(5);
  });

  it("groups tools with readable summaries without inventing execution state", async () => {
    const call = record({ id: "req_tools", turn_index: 1 });
    bridgeMocks.getRequestConversationContent.mockResolvedValue(
      content(
        call.id,
        anthropicRequest("检查代码"),
        anthropicResponse([
          {
            type: "tool_use",
            id: "read",
            name: "Read",
            input: { file_path: "src/main.ts", limit: 200 },
          },
          {
            type: "tool_use",
            id: "grep",
            name: "Grep",
            input: { pattern: "useState", path: "src" },
          },
          {
            type: "tool_use",
            id: "custom",
            name: "custom_lookup",
            input: { key: "example" },
          },
        ]),
      ),
    );
    render({
      turns: [call],
      session: { ...session, turn_count: 1, call_count: 1 },
    });
    await flush();
    await vi.waitFor(() => {
      expect(
        container.querySelector('[data-slot="tool-call-group"]'),
      ).not.toBeNull();
    });
    const group = container.querySelector('[data-slot="tool-call-group"]')!;
    expect(group.querySelector('[data-testid="conversation-tool"]')).toBeNull();
    await act(async () =>
      group.querySelector<HTMLButtonElement>("button")!.click(),
    );
    const tools = group.querySelectorAll('[data-testid="conversation-tool"]');
    expect(tools.length).toBe(3);
    expect(tools[0]!.querySelector("button")?.textContent).toContain(
      "src/main.ts",
    );
    expect(tools[0]!.textContent).not.toContain("file_path");
    expect(tools[1]!.textContent).toContain("useState");
    expect(tools[2]!.textContent).toContain('{ "key": "example" }');
    for (const tool of tools)
      expect(tool.getAttribute("data-status")).toBe("unavailable");
    await act(async () =>
      tools[0]!.querySelector<HTMLButtonElement>("button")!.click(),
    );
    await vi.waitFor(() =>
      expect(tools[0]!.textContent).toContain("file_path"),
    );
    expect(tools[0]!.textContent).toContain("当前记录中没有可读取的工具结果");
    expect(tools[0]!.querySelector('[data-status="running"]')).toBeNull();
  });

  // Painting the turns before their bodies made the user text, reply and
  // tool rows pop in a moment after the view opened.
  it("paints a session once the turn on screen has been read", async () => {
    let release!: () => void;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    bridgeMocks.getRequestConversationContent.mockImplementation(
      async (id: string) => {
        if (id === "req_5") await held;
        return contents[id]!;
      },
    );
    render();
    await flush();
    const stream = container.querySelector(
      '[data-testid="conversation-stream"]',
    )!;
    // The folded first turn has been read; the latest one has not.
    expect(bridgeMocks.getRequestConversationContent).toHaveBeenCalledWith(
      "req_1",
    );
    expect(stream.getAttribute("aria-busy")).toBe("true");
    expect(stream.classList.contains("invisible")).toBe(true);

    await act(async () => release());
    await vi.waitFor(() => {
      expect(stream.getAttribute("aria-busy")).toBe("false");
    });
    expect(stream.classList.contains("invisible")).toBe(false);
    expect(container.textContent).toContain("都在。");
  });

  it("does not hold a session back for a slow read", async () => {
    vi.useFakeTimers();
    try {
      bridgeMocks.getRequestConversationContent.mockImplementation(
        () => new Promise(() => {}),
      );
      render();
      const stream = container.querySelector(
        '[data-testid="conversation-stream"]',
      )!;
      expect(stream.getAttribute("aria-busy")).toBe("true");
      await act(async () => {
        await vi.advanceTimersByTimeAsync(300);
      });
      expect(stream.getAttribute("aria-busy")).toBe("false");
      expect(stream.classList.contains("invisible")).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("marks the latest turn while following and the turn in view after scrolling up", async () => {
    render();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    const current = () =>
      container.querySelector(
        '[data-testid="conversation-outline"] [aria-current="true"]',
      )?.textContent;
    // Nothing overflows yet, so the reader is following the end.
    expect(current()).toContain("第 2 轮");
    // Lay the turns out: the second starts below the viewport's top line
    // even when the reader has scrolled to the end.
    const turnIds = [
      ...container.querySelectorAll<HTMLElement>(
        '[data-testid="conversation-turn"]',
      ),
    ].map((turn) => turn.dataset.turnId);
    const offsets = new Map(turnIds.map((id, index) => [id, index * 400]));
    const offsetTop = Object.getOwnPropertyDescriptor(
      HTMLElement.prototype,
      "offsetTop",
    );
    Object.defineProperty(HTMLElement.prototype, "offsetTop", {
      configurable: true,
      get(this: HTMLElement) {
        return offsets.get(this.dataset.turnId) ?? 0;
      },
    });
    try {
      const scroller = container.querySelector<HTMLElement>(
        '[data-testid="conversation-stream"]',
      )!;
      let scrollTop = 300;
      Object.defineProperties(scroller, {
        scrollHeight: { configurable: true, get: () => 800 },
        clientHeight: { configurable: true, get: () => 500 },
        scrollTop: {
          configurable: true,
          get: () => scrollTop,
          set: (value: number) => {
            scrollTop = value;
          },
        },
      });
      const scrollTo = async (top: number) => {
        scroller.scrollTop = top;
        await act(async () => {
          scroller.dispatchEvent(new Event("scroll"));
        });
      };
      await scrollTo(300);
      expect(current()).toContain("第 2 轮");
      await scrollTo(0);
      expect(current()).toContain("第 1 轮");
      await scrollTo(300);
      expect(current()).toContain("第 2 轮");
    } finally {
      if (offsetTop) {
        Object.defineProperty(HTMLElement.prototype, "offsetTop", offsetTop);
      } else {
        delete (HTMLElement.prototype as { offsetTop?: number }).offsetTop;
      }
    }
  });

  it("scrolls only for real growth while following and leaves a reader who scrolled up in place", async () => {
    render();
    await flush();
    expect(container.textContent).toContain("都在。");
    const scroller = container.querySelector<HTMLElement>(
      '[data-testid="conversation-stream"]',
    )!;
    let scrollHeight = 800;
    let scrollTop = 300;
    const write = vi.fn((value: number) => {
      scrollTop = Math.min(value, scrollHeight - scroller.clientHeight);
    });
    Object.defineProperties(scroller, {
      scrollHeight: { configurable: true, get: () => scrollHeight },
      clientHeight: { configurable: true, get: () => 500 },
      scrollTop: {
        configurable: true,
        get: () => scrollTop,
        set: write,
      },
    });
    const scrollTo = async (top: number) => {
      scrollTop = top;
      await act(async () => {
        scroller.dispatchEvent(new Event("scroll"));
      });
    };
    // Native anchoring already followed the history filling in above the
    // viewport. The integer scrollHeight can still leave a fractional gap.
    await scrollTo(299.5);
    const pending: RequestSession = { ...session, status: "pending" };
    const running: RequestRecord[] = [
      ...calls.slice(0, -1),
      { ...calls[4]!, status: "pending", completed_at: null },
    ];
    render({ session: pending, turns: running });
    await flush();
    expect(write).not.toHaveBeenCalled();
    // Real growth at the end still follows the latest call.
    scrollHeight += 80;
    render({ session: pending, turns: [...running] });
    await flush();
    expect(scrollTop).toBe(380);
    expect(write).toHaveBeenCalledOnce();
    // Scrolled up: neither a tick nor a new call may move the reader.
    await scrollTo(0);
    const grown = [
      ...calls,
      record({
        id: "req_6",
        turn_index: 2,
        status: "pending",
        completed_at: null,
        started_at: "2026-10-03T01:06:00Z",
      }),
    ];
    render({ session: pending, turns: grown });
    await flush();
    expect(scrollTop).toBe(0);
    // A whole new turn is announced instead of being scrolled to.
    render({
      session: { ...pending, turn_count: 3 },
      turns: [
        ...grown,
        record({
          id: "req_7",
          turn_index: 3,
          input_preview: "再看看",
          status: "pending",
          completed_at: null,
          started_at: "2026-10-03T01:07:00Z",
        }),
      ],
    });
    await flush();
    expect(scrollTop).toBe(0);
    expect(container.textContent).toContain("1 轮新内容");
  });

  it("sums up a folded turn: its tools once in view, its reply as one line", async () => {
    const observed: Element[] = [];
    let report!: IntersectionObserverCallback;
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        constructor(callback: IntersectionObserverCallback) {
          report = callback;
        }
        observe(target: Element) {
          observed.push(target);
        }
        unobserve() {}
        disconnect() {}
      },
    );
    try {
      render();
      await vi.waitFor(() => {
        expect(container.textContent).toContain("都在。");
      });
      const turns = container.querySelectorAll(
        '[data-testid="conversation-turn"]',
      );
      const process = turns[0]!.querySelector(
        '[data-testid="conversation-process"]',
      )!;
      // The model that answered, then the reply as plain text.
      await vi.waitFor(() => {
        expect(
          process.querySelector('[data-testid="conversation-excerpt"]'),
        ).not.toBeNull();
      });
      const excerpt = process.querySelector(
        '[data-testid="conversation-excerpt"]',
      )!;
      expect(excerpt.textContent).toContain("claude-fable-5-1");
      expect(
        excerpt.querySelector('[data-slot="fade-line"]')?.textContent,
      ).toBe("修完了，两条已提交。");
      // Out of view, a folded turn reads only its ends: too little to count
      // its tools, so the line leaves them out.
      expect(process.textContent).not.toContain("工具调用");
      expect(
        bridgeMocks.getRequestConversationContent,
      ).not.toHaveBeenCalledWith("req_2");
      await act(async () => {
        report(
          observed.map(
            (target) =>
              ({ target, isIntersecting: true }) as IntersectionObserverEntry,
          ),
          {} as IntersectionObserver,
        );
      });
      await vi.waitFor(() => {
        expect(process.textContent).toContain("Read ×1 · Grep ×1 · Bash ×1");
      });
      // The turn stays folded: no call rows, and the reply is one line.
      expect(
        turns[0]!.querySelector('[data-testid="conversation-call"]'),
      ).toBeNull();
      expect(
        turns[0]!.querySelector('[data-testid="conversation-reply"]'),
      ).toBeNull();
      // An open turn shows the whole reply instead of the line.
      expect(
        turns[1]!.querySelector('[data-testid="conversation-excerpt"]'),
      ).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("hangs the reply beneath the call that wrote it and folds it there", async () => {
    const { onSelectRequest } = render();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    const turns = container.querySelectorAll(
      '[data-testid="conversation-turn"]',
    );
    // The older turn's process is folded, every row with it; opening it
    // shows the routine calls and the row of the call that wrote the reply.
    expect(
      turns[0]!.querySelector('[data-testid="conversation-call"]'),
    ).toBeNull();
    expect(
      turns[0]!.querySelector('[data-testid="conversation-reply"]'),
    ).toBeNull();
    await openFirstTurn();
    await vi.waitFor(() => {
      expect(
        turns[0]!.querySelector('[data-testid="conversation-run"]'),
      ).not.toBeNull();
    });
    const replyCall = turns[0]!.querySelector(
      '[data-testid="conversation-call"]:has([data-testid="conversation-reply"])',
    )!;
    expect(replyCall).not.toBeNull();
    expect(replyCall.textContent).toContain("第 4 次调用");
    expect(replyCall.textContent).toContain("修完了");
    // The row is a disclosure, like a run of calls: one click folds the text.
    const row = replyCall.querySelector<HTMLButtonElement>(
      'button[aria-expanded="true"]',
    )!;
    await act(async () => {
      row.click();
    });
    expect(
      replyCall.querySelector('[data-testid="conversation-reply"]'),
    ).toBeNull();
    expect(row.getAttribute("aria-expanded")).toBe("false");
    expect(onSelectRequest).not.toHaveBeenCalled();
    await act(async () => {
      row.click();
    });
    expect(
      replyCall.querySelector('[data-testid="conversation-reply"]'),
    ).not.toBeNull();
    // Inspecting the call is its own control on every row.
    await act(async () => {
      replyCall
        .querySelector<HTMLButtonElement>(
          '[data-testid="conversation-inspect"]',
        )!
        .click();
    });
    expect(onSelectRequest).toHaveBeenCalledWith("req_4");
    expect(
      turns[0]!.querySelectorAll('[data-testid="conversation-reply"]'),
    ).toHaveLength(1);
    // What the model thought is one folded line beneath the call that wrote
    // the reply, timed from the first streamed token to the first answer
    // token; the text itself waits for a click.
    const thought = replyCall.querySelector<HTMLElement>(
      '[data-testid="conversation-reasoning"]',
    )!;
    expect(thought.textContent).toContain("思考过程 · 6.1 s");
    expect(thought.textContent).not.toContain("最后核对一遍");
    await act(async () => {
      thought.querySelector("button")!.click();
    });
    expect(thought.textContent).toContain("最后核对一遍。");
    // A turn of one call folds its thinking and answer from that call's row,
    // as a longer loop does. Without stream timing the line has no duration.
    expect(
      turns[1]!.querySelector('[data-testid="conversation-reasoning"] button')!
        .textContent,
    ).toBe("思考过程");
    expect(turns[1]!.textContent).not.toContain("用户要确认改动是否都在");
    const singleRow = turns[1]!.querySelector<HTMLButtonElement>(
      '[data-testid="conversation-call"] button[aria-expanded="true"]',
    )!;
    expect(singleRow.textContent).toContain("第 1 次调用");
    expect(turns[1]!.textContent).toContain("都在。");
    await act(async () => {
      singleRow.click();
    });
    expect(turns[1]!.textContent).not.toContain("都在。");
    expect(turns[1]!.textContent).not.toContain("思考过程");
  });

  it("shows the narration of a folded run once it is expanded", async () => {
    render();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    await openFirstTurn();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("第 1–2 次调用");
    });
    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(
          '[data-testid="conversation-run"] > div > button',
        )!
        .click();
    });
    expect(
      container.querySelector('[data-testid="conversation-narration"]')
        ?.textContent,
    ).toContain("先看一下现状");
    expect(container.textContent).toContain("≈ 2.0 s 后发起下一次调用");
  });

  it("selects a call and docks the inspector in place of the outline", async () => {
    const { onSelectRequest } = render();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    expect(
      container.querySelector('[data-testid="conversation-outline"]'),
    ).not.toBeNull();
    const outline = container.querySelector(
      '[data-testid="conversation-outline"]',
    );
    expect(outline?.textContent).toContain("2 轮");
    expect(outline?.textContent).toContain("再确认一下");
    await openFirstTurn();
    await vi.waitFor(() => {
      expect(
        container.querySelector('[data-request-id="req_3"]'),
      ).not.toBeNull();
    });
    await act(async () => {
      container
        .querySelector<HTMLButtonElement>('[data-request-id="req_3"]')!
        .click();
    });
    expect(onSelectRequest).toHaveBeenCalledWith("req_3");
    render({ selectedRequestId: "req_3" });
    await flush();
    expect(
      container.querySelector('[data-testid="trajectory-inspector"]'),
    ).not.toBeNull();
    expect(
      container.querySelector('[data-testid="conversation-outline"]'),
    ).toBeNull();
    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(
          '[data-testid="trajectory-inspector-close"]',
        )!
        .click();
    });
    expect(
      container.querySelector('[data-testid="conversation-outline"]'),
    ).not.toBeNull();
  });

  it("asks for the selected call's bodies only while the docked inspector shows", async () => {
    const demand = vi.fn<AuditDemand>();
    render({}, demand);
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    await openFirstTurn();
    // Reading the stream needs none of the captured bodies.
    expect(demand).not.toHaveBeenCalled();
    await vi.waitFor(() => {
      expect(
        container.querySelector('[data-request-id="req_3"]'),
      ).not.toBeNull();
    });
    await act(async () => {
      container
        .querySelector<HTMLButtonElement>('[data-request-id="req_3"]')!
        .click();
    });
    render({ selectedRequestId: "req_3" }, demand);
    await flush();
    expect(
      container.querySelector('[data-testid="trajectory-inspector"]'),
    ).not.toBeNull();
    expect(demand.mock.calls).toEqual([[1]]);

    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(
          '[data-testid="trajectory-inspector-close"]',
        )!
        .click();
    });
    expect(demand.mock.calls).toEqual([[1], [-1]]);
  });

  it("names a dropped file by its file name and copies the message as sent", async () => {
    const path = "/Users/me/Desktop/Snapzy/Snapzy_2026-10-12_22-45-20_345.png";
    bridgeMocks.getRequestConversationContent.mockImplementation(
      async (id: string) =>
        content(
          id,
          anthropicRequest(`${path}这是什么`),
          anthropicResponse([{ type: "text", text: "一张终端截图。" }]),
        ),
    );
    vi.mocked(copyFeedback.copy).mockClear();
    render({ turns: [calls[4]!] });
    await vi.waitFor(() => {
      expect(container.textContent).toContain("一张终端截图。");
    });
    const user = container.querySelector('[data-testid="conversation-user"]')!;
    const file = user.querySelector('[data-testid="conversation-file"]');
    expect(file?.textContent).toBe("Snapzy_2026-10-12_22-45-20_345.png");
    expect(file?.getAttribute("title")).toBe(path);
    expect(user.textContent).toBe("Snapzy_2026-10-12_22-45-20_345.png这是什么");
    expect(
      container.querySelector('[data-testid="conversation-outline"]')
        ?.textContent,
    ).toContain("Snapzy_2026-10-12_22-45-20_345.png这是什么");
    expect(container.textContent).not.toContain("/Users/me");
    const copy = [
      ...container.querySelectorAll<HTMLButtonElement>(
        '[data-testid="conversation-turn"] button',
      ),
    ].find((button) => button.textContent === "复制")!;
    await act(async () => {
      copy.click();
    });
    expect(copyFeedback.copy).toHaveBeenCalledWith(
      expect.stringMatching(/^conversation-user:/),
      `${path}这是什么`,
    );
  });

  it("falls back to the preview and says the bodies are locked", async () => {
    bridgeMocks.getRequestConversationContent.mockImplementation(
      async (id: string) =>
        ({
          request_id: id,
          request_body: null,
          response_content: null,
          upstream_request_body: null,
          upstream_response_content: null,
          http_meta: null,
          upstream_http_meta: null,
          withheld: {
            request_body: {
              reason: "raw_locked",
              raw_available: true,
              media_type: "application/json",
              truncated: false,
              captured_bytes: 10,
            },
          },
        }) as unknown as AuditContent,
    );
    const onUnlockRaw = vi.fn();
    render({ onUnlockRaw });
    await vi.waitFor(() => {
      expect(
        container.querySelector('[data-testid="conversation-locked"]'),
      ).not.toBeNull();
    });
    const user = container.querySelector('[data-testid="conversation-user"]');
    expect(user?.textContent).toContain("修这四条");
    // The notice at the top says it once; nothing below repeats it.
    const stream = container.querySelector(
      '[data-testid="conversation-stream"]',
    )!;
    const notice = stream.querySelector('[data-testid="conversation-locked"]')!;
    expect(
      (stream.textContent ?? "").replace(notice.textContent ?? "", ""),
    ).not.toContain("锁定");
    // The response is unreadable, so the tool count is unknown, not zero.
    expect(container.textContent).not.toContain("次工具调用");
    expect(
      container.querySelector('[data-testid="conversation-reply"]'),
    ).toBeNull();
    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(
          '[data-testid="conversation-locked"] button',
        )!
        .click();
    });
    expect(onUnlockRaw).toHaveBeenCalled();
  });

  it("explains missing capture without reading anything twice", async () => {
    const uncaptured = calls.map((call) => ({
      ...call,
      audit: {
        ...audit,
        request_body_captured: false,
        response_content_captured: false,
      },
    }));
    bridgeMocks.getRequestConversationContent.mockImplementation(
      async (id: string) =>
        ({
          request_id: id,
          request_body: null,
          response_content: null,
          upstream_request_body: null,
          upstream_response_content: null,
          http_meta: null,
          upstream_http_meta: null,
          withheld: {},
        }) as unknown as AuditContent,
    );
    render({ turns: uncaptured });
    await flush();
    expect(
      container.querySelector('[data-testid="conversation-uncaptured"]'),
    ).not.toBeNull();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("4 次调用");
    });
    // Only the notice at the top mentions the missing bodies.
    expect(container.textContent?.split("未捕获").length).toBe(2);
    expect(container.textContent).not.toContain("次工具调用");
  });

  // Counting tools as each read landed made a finished turn tick up as if it
  // were still running.
  it("names a finished turn's tools once every call is read", async () => {
    let release!: () => void;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    bridgeMocks.getRequestConversationContent.mockImplementation(
      async (id: string) => {
        if (id === "req_2") await held;
        return contents[id]!;
      },
    );
    render();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    await openFirstTurn();
    const turn = container.querySelector('[data-testid="conversation-turn"]')!;
    const process = turn.querySelector('[data-testid="conversation-process"]')!;
    await vi.waitFor(() => {
      expect(process.textContent).toContain("正在读取 3 / 4 次调用的内容");
    });
    expect(process.textContent).not.toContain("工具调用");
    expect(process.textContent).not.toContain("×");
    // The routine run waits for its unread call too.
    const run = turn.querySelector('[data-testid="conversation-run"]')!;
    expect(run.textContent).toContain("第 1–2 次调用");
    expect(run.textContent).not.toContain("×");
    await act(async () => release());
    await vi.waitFor(() => {
      expect(process.textContent).toContain("Read ×1 · Grep ×1 · Bash ×1");
    });
    expect(run.textContent).toContain("Read ×1 · Grep ×1");
  });

  it("reopens a conversation on what the last view read", async () => {
    const contentCache: ConversationContentCache = new Map();
    render({ contentCache });
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    await openFirstTurn();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("Read ×1 · Grep ×1 · Bash ×1");
    });
    expect(bridgeMocks.getRequestConversationContent).toHaveBeenCalledTimes(5);
    // Back to the list and in again: the view paints at once, the folded
    // turn already names its tools, and nothing is read twice.
    act(() => root.unmount());
    root = createRoot(container);
    render({ contentCache });
    const stream = container.querySelector(
      '[data-testid="conversation-stream"]',
    )!;
    expect(stream.getAttribute("aria-busy")).toBe("false");
    const turn = container.querySelector('[data-testid="conversation-turn"]')!;
    expect(
      turn.querySelector('button[aria-expanded="false"]')?.textContent,
    ).toContain("Read ×1 · Grep ×1 · Bash ×1");
    await flush();
    expect(bridgeMocks.getRequestConversationContent).toHaveBeenCalledTimes(5);
  });

  it("keeps neither a running call nor a raw part for the next view", async () => {
    const contentCache: ConversationContentCache = new Map();
    const turns = [
      calls[4]!,
      record({
        id: "req_raw",
        turn_index: 3,
        started_at: "2026-10-03T01:06:00Z",
        completed_at: "2026-10-03T01:06:05Z",
      }),
      record({
        id: "req_live",
        turn_index: 4,
        status: "pending",
        http_status: null,
        latency_ms: null,
        started_at: "2026-10-03T01:07:00Z",
        completed_at: null,
      }),
    ];
    bridgeMocks.getRequestConversationContent.mockImplementation(
      async (id: string) => {
        const read = content(
          id,
          anthropicRequest("看看"),
          anthropicResponse([{ type: "text", text: `答 ${id}` }]),
        );
        return id === "req_raw"
          ? {
              ...read,
              request_body: { ...read.request_body!, exposure: "raw" },
            }
          : read;
      },
    );
    const live = { ...session, status: "pending" as const };
    render({ contentCache, session: live, turns });
    await vi.waitFor(() => {
      expect(bridgeMocks.getRequestConversationContent).toHaveBeenCalledTimes(
        3,
      );
    });
    await flush();
    act(() => root.unmount());
    root = createRoot(container);
    bridgeMocks.getRequestConversationContent.mockClear();
    render({ contentCache, session: live, turns });
    await vi.waitFor(() => {
      expect(bridgeMocks.getRequestConversationContent).toHaveBeenCalledTimes(
        2,
      );
    });
    await flush();
    expect(
      bridgeMocks.getRequestConversationContent.mock.calls
        .map(([id]) => id)
        .sort(),
    ).toEqual(["req_live", "req_raw"]);
  });

  // A retried call counts its failed attempts, which arrive after the turns;
  // painting first made a finished turn's calls and failures jump.
  it("paints a retried call together with its attempts", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const retried = calls.map((call) =>
        call.id === "req_5" ? { ...call, child_count: 1 } : call,
      );
      const attempt = record({
        id: "req_5_retry",
        parent_request_id: "req_5",
        turn_index: 2,
        status: "failed",
        http_status: 529,
        latency_ms: 1_000,
        usage: null,
        started_at: "2026-10-03T01:04:58Z",
        completed_at: "2026-10-03T01:04:59Z",
      });
      render({ turns: retried });
      await flush(12);
      const stream = container.querySelector(
        '[data-testid="conversation-stream"]',
      )!;
      // The latest turn has been read; only its attempt is missing.
      expect(
        container.querySelector('[data-testid="conversation-reasoning"]'),
      ).not.toBeNull();
      expect(stream.getAttribute("aria-busy")).toBe("true");
      render({ turns: retried, childrenByRoot: { req_5: [attempt] } });
      expect(stream.getAttribute("aria-busy")).toBe("false");
      const latest = container.querySelectorAll(
        '[data-testid="conversation-process"]',
      )[1]!;
      expect(latest.textContent).toContain("2 次调用");
      expect(latest.textContent).toContain("1 次失败");
    } finally {
      vi.useRealTimers();
    }
  });

  it("reads the turns on screen before the ends of the others", async () => {
    const observed: Element[] = [];
    let report!: IntersectionObserverCallback;
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        constructor(callback: IntersectionObserverCallback) {
          report = callback;
        }
        observe(target: Element) {
          observed.push(target);
        }
        unobserve() {}
        disconnect() {}
      },
    );
    const held = new Map<string, () => void>();
    bridgeMocks.getRequestConversationContent.mockImplementation(
      (id: string) =>
        new Promise((resolve) => {
          held.set(id, () =>
            resolve(
              content(
                id,
                anthropicRequest("看看"),
                anthropicResponse([{ type: "text", text: "好" }]),
              ),
            ),
          );
        }),
    );
    const turns = [
      ["req_a", 1],
      ["req_b1", 2],
      ["req_b2", 2],
      ["req_b3", 2],
      ["req_c", 3],
    ].map(([id, turnIndex], index) =>
      record({
        id: id as string,
        turn_index: turnIndex as number,
        started_at: `2026-10-03T01:0${index}:00Z`,
        completed_at: `2026-10-03T01:0${index}:10Z`,
      }),
    );
    const order = () =>
      bridgeMocks.getRequestConversationContent.mock.calls.map(([id]) => id);
    try {
      render({ turns, session: { ...session, turn_count: 3 } });
      await flush();
      expect(order()).toEqual(["req_c", "req_b1"]);
      // The middle turn scrolls into view while those two are read.
      const middle = observed.find(
        (target) => (target as HTMLElement).dataset.turnId === "turn:2",
      )!;
      await act(async () => {
        report(
          [
            {
              target: middle,
              isIntersecting: true,
            } as IntersectionObserverEntry,
          ],
          {} as IntersectionObserver,
        );
      });
      while (held.size > 0) {
        const [id, resolve] = held.entries().next().value!;
        held.delete(id);
        await act(async () => resolve());
        await flush();
      }
      // Its middle call is read before the off-screen turn's only call.
      expect(order()).toEqual(["req_c", "req_b1", "req_b3", "req_b2", "req_a"]);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("notes compactions and summary calls, and folds calls that missed the cache", async () => {
    render({
      context: {
        calls: [
          { request_id: "req_1", tokens: 50_000 },
          { request_id: "req_2", tokens: 60_000 },
          { request_id: "req_3", tokens: 70_000 },
          { request_id: "req_4", tokens: 80_000 },
          { request_id: "req_5", tokens: 9_000 },
        ],
        compactions: [
          {
            request_id: "req_5",
            summary_request_id: "req_4",
            before_tokens: 80_000,
            after_tokens: 9_000,
            marked: false,
          },
        ],
        cache_misses: [
          {
            request_id: "req_2",
            reason: "model_changed",
            rewritten_tokens: 50_000,
            extra_usd: "0.120000000",
          },
        ],
      },
    });
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    // The latest turn opens with the divider above its first call.
    const divider = container.querySelector(
      '[data-testid="conversation-compaction"]',
    );
    expect(divider?.textContent).toBe("上下文压缩8万 \u2192 9,000看摘要");
    await openFirstTurn();
    await vi.waitFor(() => {
      expect(container.textContent).toContain("Read ×1 · Grep ×1 · Bash ×1");
    });
    const first = container.querySelectorAll(
      '[data-testid="conversation-turn"]',
    )[0]!;
    // A call that missed the cache is routine: it folds into the run around
    // it, and the miss stays in the context view.
    expect(container.textContent).not.toContain("缓存没命中");
    expect(
      first.querySelector('[data-testid="conversation-run"]'),
    ).not.toBeNull();
    expect(
      first.querySelector(
        '[data-testid="conversation-inspect"][data-request-id="req_2"]',
      ),
    ).toBeNull();
    const summaryCall = first.querySelector(
      '[data-testid="conversation-summary-call"]',
    );
    expect(summaryCall?.textContent).toBe("写压缩摘要");
    expect(
      summaryCall?.closest('[data-testid="conversation-call"]')?.textContent,
    ).toContain("第 4 次调用");
  });

  it("notes new memory, a marked compaction and an asked summary from the records", async () => {
    const memoryPath = "~/.claude/projects/~-proj/memory/MEMORY.md";
    const written = {
      kind: "memory" as const,
      name: "MEMORY.md",
      path: memoryPath,
    };
    const turns = calls.map((call) => {
      switch (call.id) {
        case "req_2":
          return {
            ...call,
            context: {
              items: [],
              memory_writes: [
                {
                  ...written,
                  title: "No jitter-sensitive tests",
                  entry: "no-jitter.md",
                },
              ],
            },
          };
        case "req_3":
          // The same history sent again repeats the write.
          return {
            ...call,
            context: {
              items: [],
              memory_writes: [
                {
                  ...written,
                  title: "No jitter-sensitive tests",
                  entry: "no-jitter.md",
                },
              ],
            },
          };
        case "req_4":
          return {
            ...call,
            context: { items: [], memory_writes: [], summary: true },
          };
        case "req_5":
          return {
            ...call,
            context: { items: [], memory_writes: [], compacted: "fp1_summary" },
          };
        default:
          return call;
      }
    });
    render({
      turns,
      context: {
        calls: [
          { request_id: "req_1", tokens: 50_000 },
          { request_id: "req_2", tokens: 60_000 },
          { request_id: "req_3", tokens: 70_000 },
          { request_id: "req_4", tokens: 402_000 },
          { request_id: "req_5", tokens: 35_000 },
        ],
        // The client marked the compaction; no summary call was matched.
        compactions: [
          {
            request_id: "req_5",
            before_tokens: 402_000,
            after_tokens: 35_000,
            marked: true,
          },
        ],
        cache_misses: [],
      },
    });
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    expect(
      container.querySelector('[data-testid="conversation-compaction"]')
        ?.textContent,
    ).toBe("上下文压缩40.2万 \u2192 3.5万看摘要");
    await openFirstTurn();
    await vi.waitFor(() => {
      expect(
        container.querySelector('[data-testid="conversation-memory"]'),
      ).not.toBeNull();
    });
    const lines = container.querySelectorAll<HTMLElement>(
      '[data-testid="conversation-memory"]',
    );
    expect(lines).toHaveLength(1);
    expect(lines[0]!.textContent).toBe(
      "新增记忆「No jitter-sensitive tests」MEMORY.md看内容",
    );
    expect(lines[0]!.getAttribute("title")).toBe(memoryPath);
    expect(
      lines[0]!.closest('[data-testid="conversation-call"]')?.textContent,
    ).toContain("第 2 次调用");
    const summaryCall = container.querySelector(
      '[data-testid="conversation-summary-call"]',
    );
    expect(
      summaryCall?.closest('[data-testid="conversation-call"]')?.textContent,
    ).toContain("第 4 次调用");
  });

  it("opens the new memory and the summary a captured call carried", async () => {
    const memoryDir = "~/.claude/projects/~-proj/memory";
    const turns = (captured: boolean) =>
      calls.map((call) => ({
        ...call,
        audit: { ...audit, request_body_captured: captured },
        ...(call.id === "req_2"
          ? {
              context: {
                items: [],
                memory_writes: [
                  {
                    kind: "memory" as const,
                    name: "MEMORY.md",
                    path: `${memoryDir}/MEMORY.md`,
                    title: "No jitter-sensitive tests",
                    entry: "no-jitter.md",
                  },
                ],
              },
            }
          : {}),
      }));
    const context = {
      calls: [
        { request_id: "req_4", tokens: 402_000 },
        { request_id: "req_5", tokens: 35_000 },
      ],
      compactions: [
        {
          request_id: "req_5",
          before_tokens: 402_000,
          after_tokens: 35_000,
          marked: true,
        },
      ],
      cache_misses: [],
    };
    bridgeMocks.getRequestContextTexts.mockImplementation(
      async (requestId: string) =>
        requestId === "req_5"
          ? {
              request_id: requestId,
              items: [],
              writes: [],
              summary: "Fixed four issues; vet is clean.",
            }
          : {
              request_id: requestId,
              items: [],
              writes: [
                {
                  kind: "memory",
                  name: "no-jitter.md",
                  path: `${memoryDir}/no-jitter.md`,
                  content: "Wait on done channels, not sleeps.",
                },
              ],
            },
    );
    const link = (label: string) =>
      [...container.querySelectorAll("button")].find(
        (button) => button.textContent === label,
      );
    const closeDialog = async () => {
      await act(async () => {
        document.dispatchEvent(
          new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
        );
      });
      await settleClosedLayer();
      expect(document.querySelector('[role="dialog"]')).toBeNull();
    };

    render({ turns: turns(true), context });
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    // The summary is the history the call after the compaction started from.
    await act(async () => link("看摘要")!.click());
    await flush();
    expect(bridgeMocks.getRequestContextTexts).toHaveBeenCalledWith("req_5");
    let dialog = document.querySelector('[role="dialog"]');
    expect(dialog?.querySelector("h2")?.textContent).toBe("压缩摘要");
    expect(
      dialog?.querySelector('[data-slot="code-block-content"]')?.textContent,
    ).toBe("Fixed four issues; vet is clean.");
    await closeDialog();

    await openFirstTurn();
    await vi.waitFor(() => {
      expect(link("看内容")).toBeDefined();
    });
    await act(async () => link("看内容")!.click());
    await flush();
    expect(bridgeMocks.getRequestContextTexts).toHaveBeenLastCalledWith(
      "req_2",
    );
    dialog = document.querySelector('[role="dialog"]');
    expect(dialog?.querySelector("h2")?.textContent).toBe(
      "新增记忆「No jitter-sensitive tests」",
    );
    expect(
      dialog?.querySelector('[data-slot="code-block-content"]')?.textContent,
    ).toBe("Wait on done channels, not sleeps.");
    await closeDialog();

    // Without the request body there is nothing to open.
    render({ turns: turns(false), context });
    await flush();
    expect(
      container.querySelector('[data-testid="conversation-compaction"]')
        ?.textContent,
    ).toBe("上下文压缩40.2万 \u2192 3.5万");
    expect(
      container.querySelector('[data-testid="conversation-memory"]')
        ?.textContent,
    ).toBe("新增记忆「No jitter-sensitive tests」MEMORY.md");
  });

  it("opens a new memory in the memory tab, a rules write in its text", async () => {
    const onOpenMemory = vi.fn();
    const turns = calls.map((call) =>
      call.id === "req_2"
        ? {
            ...call,
            client_type: "claude_code" as const,
            project: "~/proj",
            context: {
              items: [],
              memory_writes: [
                {
                  kind: "memory" as const,
                  name: "MEMORY.md",
                  title: "No jitter-sensitive tests",
                  entry: "no-jitter.md",
                },
                { kind: "rules" as const, name: "AGENTS.md", title: "Run vet" },
              ],
            },
          }
        : call,
    );
    render({ turns, onOpenMemory });
    await vi.waitFor(() => {
      expect(container.textContent).toContain("都在。");
    });
    await openFirstTurn();
    await vi.waitFor(() => {
      expect(
        container.querySelectorAll('[data-testid="conversation-memory"]'),
      ).toHaveLength(2);
    });
    const [memoryLine, rulesLine] = container.querySelectorAll<HTMLElement>(
      '[data-testid="conversation-memory"]',
    );
    // The memory opens without a captured body: the tab shows its history.
    await act(async () => memoryLine!.querySelector("button")!.click());
    expect(onOpenMemory).toHaveBeenCalledWith({
      file: "no-jitter.md",
      project: "~/proj",
      clientType: "claude_code",
    });
    // A rules write has no memory to open; it shows the captured text.
    bridgeMocks.getRequestContextTexts.mockResolvedValue({
      request_id: "req_2",
      items: [],
      writes: [{ kind: "rules", name: "AGENTS.md", content: "Run vet." }],
      reads: [],
    });
    await act(async () => rulesLine!.querySelector("button")!.click());
    await flush();
    expect(onOpenMemory).toHaveBeenCalledTimes(1);
    expect(bridgeMocks.getRequestContextTexts).toHaveBeenCalledWith("req_2");
    expect(
      document.querySelector('[role="dialog"] [data-slot="code-block-content"]')
        ?.textContent,
    ).toBe("Run vet.");
    await act(async () => {
      document.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
      );
    });
    await settleClosedLayer();
  });
});
