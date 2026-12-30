import { describe, expect, it } from "vitest";
import droidCatalog from "../../../core/droidcatalog/models.json";

import {
  vertexBaseURL,
  vertexLocation,
  validVertexConnection,
  activeServiceRisk,
  bestConversionTarget,
  hasPlanUsage,
  modelFormatLabels,
  parseService,
  parseServicePage,
  parseServiceRecord,
  parseServiceModelProbe,
  parseSubscriptionRiskEvents,
  pruneModelProtocols,
  sameModelProtocols,
  serviceBuiltinModelProtocol,
  serviceModelFormats,
  serviceStatusLabel,
  subscriptionRiskLabel,
  serviceBuiltinRedirects,
  supportsResponsesWebSocket,
  withClaudeCodeRedirects,
  withDiscoveredModelProtocols,
  withModelProtocols,
} from "./service-model";

const createdAt = "2026-07-28T12:00:00Z";

describe("service model", () => {
  it("reads saved Vertex providers with an implicit project or Express key", () => {
    for (const scheme of [
      "google_service_account",
      "google_api_key",
    ] as const) {
      const value = {
        id: "service_vertex",
        name: "Vertex",
        kind: "vertex",
        enabled: true,
        http: {
          base_url: "https://us-east5-aiplatform.googleapis.com",
          auth: { scheme },
          credential_ref: "local://service/service_vertex",
        },
        models: ["gemini-test"],
        capabilities: [
          {
            protocol: "google.generate_content",
            mode: "native",
            streaming: true,
          },
          {
            protocol: "openai.chat",
            mode: "native",
            streaming: true,
            convert_to: "google.generate_content",
          },
        ],
        created_at: createdAt,
        updated_at: createdAt,
      };
      expect(parseService(value).http).toEqual(value.http);
      if (scheme === "google_api_key") {
        expect(() =>
          parseService({
            ...value,
            capabilities: [
              { protocol: "openai.chat", mode: "native", streaming: true },
            ],
          }),
        ).toThrow("unsupported Vertex");
        expect(serviceModelFormats("vertex", scheme)).toEqual([
          "google.generate_content",
        ]);
      }
    }
    expect(
      vertexLocation("https://us-east5-aiplatform.googleapis.com/v1"),
    ).toBe("us-east5");
    expect(vertexLocation(vertexBaseURL("eu"))).toBe("eu");
  });
  it("round trips Vertex configuration and restricts upstream formats", () => {
    const value = {
      id: "service_vertex",
      name: "Vertex",
      kind: "vertex",
      enabled: true,
      models: ["gemini-test", "claude-test@20250101", "meta/llama-test-maas"],
      capabilities: [
        { protocol: "openai.chat", mode: "native", streaming: true },
      ],
      http: {
        base_url: vertexBaseURL("eu"),
        auth: { scheme: "google_service_account" },
        vertex: { project_id: "vertex-test", location: "eu" },
        credential_ref: "local://service/service_vertex",
      },
      created_at: createdAt,
      updated_at: createdAt,
    };
    expect(parseService(value).http).toEqual(value.http);
    expect(serviceModelFormats("vertex")).not.toContain("openai.responses");
    expect(
      supportsResponsesWebSocket({
        ...parseService(value),
        capabilities: [
          { protocol: "openai.responses", mode: "native", streaming: true },
        ],
      }),
    ).toBe(false);
    expect(
      value.models.map((model) => serviceBuiltinModelProtocol("vertex", model)),
    ).toEqual([undefined, undefined, undefined]);
    for (const protocol of serviceModelFormats("vertex")) {
      const capabilities = [
        {
          protocol: "openai.responses",
          mode: "native",
          streaming: true,
          convert_to: protocol,
        },
      ];
      const model_protocols = [{ model: value.models[0], protocol }];
      expect(
        parseService({ ...value, capabilities, model_protocols }),
      ).toMatchObject({ capabilities, model_protocols });
      expect(
        withDiscoveredModelProtocols(
          "vertex",
          [],
          [],
          value.models,
          model_protocols,
        ),
      ).toEqual([]);
      expect(
        withDiscoveredModelProtocols(
          "vertex",
          model_protocols,
          value.models,
          value.models,
          [],
        ),
      ).toEqual(model_protocols);
    }
    for (const capability of [
      { protocol: "openai.responses" },
      { protocol: "openai.chat", convert_to: "openai.responses" },
      { protocol: "openai.embeddings" },
    ]) {
      expect(() =>
        parseService({
          ...value,
          capabilities: [{ mode: "native", streaming: false, ...capability }],
        }),
      ).toThrow("unsupported Vertex");
    }
    expect(() =>
      parseService({
        ...value,
        model_protocols: [
          { model: value.models[0], protocol: "openai.responses" },
        ],
      }),
    ).toThrow("unsupported Vertex");
    expect(() => parseService({ ...value, kind: "custom" })).toThrow();
    expect(() =>
      parseService({
        ...value,
        http: { ...value.http, base_url: "https://other.example" },
      }),
    ).toThrow();
    expect(() =>
      parseService({
        ...value,
        http: { ...value.http, credential_hint: "…json" },
      }),
    ).toThrow();
    expect(() =>
      parseService({
        ...value,
        http: {
          ...value.http,
          vertex: { ...value.http.vertex, unknown: true },
        },
      }),
    ).toThrow();
    expect(
      validVertexConnection({
        project_id: "vertex-test",
        location: "../global",
      }),
    ).toBe(false);
    expect(vertexBaseURL("global")).toBe("https://aiplatform.googleapis.com");
    expect(vertexBaseURL("us-central1")).toBe(
      "https://us-central1-aiplatform.googleapis.com",
    );
    expect(vertexBaseURL("us")).toBe(
      "https://aiplatform.us.rep.googleapis.com",
    );
  });

  it("parses HTTP and subscription services from one page", () => {
    const page = parseServicePage({
      items: [
        {
          id: "service_codex_personal",
          name: "Codex personal",
          kind: "codex_subscription",
          enabled: true,
          models: [],
          capabilities: [
            {
              protocol: "openai.responses",
              mode: "native",
              streaming: true,
            },
          ],
          subscription: {
            provider: "openai_codex",
            status: "connected",
            account_hint: "acct***01",
            credential_ref:
              "keyring://astrlink.subscription.openai_codex/service_codex_personal",
          },
          created_at: createdAt,
          updated_at: createdAt,
        },
        {
          id: "service_gateway",
          name: "new-api",
          kind: "newapi",
          enabled: true,
          models: ["gpt-5"],
          capabilities: [
            {
              protocol: "openai.responses",
              mode: "delegated",
              streaming: true,
            },
          ],
          http: {
            base_url: "https://gateway.example/v1",
            auth: { scheme: "bearer" },
            credential_ref: "local://service/service_gateway",
          },
          created_at: createdAt,
          updated_at: createdAt,
        },
      ],
      next_cursor: null,
    });

    expect(page.items.map((service) => service.kind)).toEqual([
      "codex_subscription",
      "newapi",
    ]);
    expect(page.items[0].subscription?.status).toBe("connected");
    expect(page.items[1].http?.base_url).toBe("https://gateway.example/v1");
  });

  it("parses Grok subscription services and binds them to the xai_grok provider", () => {
    const grok = parseService({
      id: "service_grok_personal",
      name: "Grok",
      kind: "grok_subscription",
      enabled: true,
      models: ["grok-4.5"],
      capabilities: [
        { protocol: "openai.responses", mode: "native", streaming: true },
        { protocol: "openai.chat", mode: "native", streaming: true },
        { protocol: "openai.models", mode: "native", streaming: false },
      ],
      subscription: {
        provider: "xai_grok",
        status: "connected",
        account_hint: "user***42",
        credential_ref: "keyring://astrlink/subscription/service_grok_personal",
      },
      created_at: createdAt,
      updated_at: createdAt,
    });
    expect(grok.kind).toBe("grok_subscription");
    expect(grok.subscription?.provider).toBe("xai_grok");
    expect(() =>
      parseService({
        id: "service_grok_personal",
        name: "Grok",
        kind: "grok_subscription",
        enabled: true,
        models: [],
        capabilities: [],
        subscription: { provider: "openai_codex", status: "disconnected" },
        created_at: createdAt,
        updated_at: createdAt,
      }),
    ).toThrow(/provider does not match service kind/);
  });

  it("parses the Claude subscription mode", () => {
    const claude = {
      id: "service_claude_official",
      name: "Claude Code",
      kind: "claude_subscription",
      enabled: true,
      models: [],
      capabilities: [],
      subscription: {
        provider: "claude_code",
        status: "connected",
        mode: "official",
      },
      created_at: createdAt,
      updated_at: createdAt,
    };
    expect(parseService(claude).subscription?.mode).toBe("official");
    expect(
      parseService({
        ...claude,
        subscription: { provider: "claude_code", status: "connected" },
      }).subscription?.mode,
    ).toBeUndefined();
    expect(() =>
      parseService({
        ...claude,
        subscription: { ...claude.subscription, mode: "cli" },
      }),
    ).toThrow(/unknown subscription mode/);
  });

  it("parses Copilot subscription services and keeps Responses off WebSocket", () => {
    const copilot = parseService({
      id: "service_copilot_personal",
      name: "GitHub Copilot",
      kind: "copilot_subscription",
      enabled: true,
      models: ["claude-sonnet-4.6", "gpt-5.4"],
      capabilities: [
        { protocol: "anthropic.messages", mode: "native", streaming: true },
        { protocol: "openai.responses", mode: "native", streaming: true },
        { protocol: "openai.chat", mode: "native", streaming: true },
        { protocol: "openai.models", mode: "native", streaming: false },
      ],
      subscription: {
        provider: "github_copilot",
        status: "connected",
        account_hint: "5832***31",
        credential_ref: "local://subscription/service_copilot_personal",
      },
      created_at: createdAt,
      updated_at: createdAt,
    });
    expect(copilot.subscription?.provider).toBe("github_copilot");
    expect(supportsResponsesWebSocket(copilot)).toBe(false);
    const droid = parseService({
      id: "service_droid_personal",
      name: "Droid",
      kind: "droid_subscription",
      enabled: true,
      models: ["claude-opus-4-6", "gpt-5.4", "glm-5.3"],
      capabilities: [
        { protocol: "anthropic.messages", mode: "native", streaming: true },
        { protocol: "openai.responses", mode: "native", streaming: true },
        { protocol: "openai.chat", mode: "native", streaming: true },
        { protocol: "openai.models", mode: "native", streaming: false },
      ],
      subscription: {
        provider: "factory_droid",
        status: "connected",
        account_hint: "fact***-7",
        credential_ref: "local://subscription/service_droid_personal",
      },
      created_at: createdAt,
      updated_at: createdAt,
    });
    expect(droid.subscription?.provider).toBe("factory_droid");
    expect(supportsResponsesWebSocket(droid)).toBe(false);
    // A task plugin's provider answers Responses through its tasks.
    expect(
      supportsResponsesWebSocket({
        kind: "plugin",
        capabilities: [
          { protocol: "openai.responses", mode: "native", streaming: true },
        ],
        plugin: { key: "sora", provider: "task" },
      }),
    ).toBe(false);
  });

  it("parses a provider's own redirect rules", () => {
    const service = (extra: Record<string, unknown>) =>
      parseService({
        id: "service_api_redirects",
        name: "API",
        kind: "openai",
        enabled: true,
        models: ["gpt-5.4"],
        capabilities: [
          { protocol: "openai.chat", mode: "native", streaming: true },
        ],
        http: {
          base_url: "https://api.example/v1",
          auth: { scheme: "none" },
        },
        created_at: createdAt,
        updated_at: createdAt,
        ...extra,
      });
    expect(service({}).model_redirects).toBeUndefined();
    expect(
      service({
        model_redirects: [{ from: "gpt-5", to: "gpt-5.4", enabled: true }],
      }).model_redirects,
    ).toEqual([{ from: "gpt-5", to: "gpt-5.4", enabled: true }]);
    expect(() =>
      service({
        model_redirects: [
          { from: "a", to: "b", enabled: true },
          { from: "b", to: "c", enabled: true },
        ],
      }),
    ).toThrow(/model_redirects/);
  });

  it("adds a Claude Code rule for each new Copilot Claude model without a built-in row", () => {
    const kept = { from: "claude-opus-4-6", to: "gpt-5.4", enabled: false };
    expect(serviceBuiltinRedirects("copilot_subscription")).toContainEqual({
      from: "claude-sonnet-4-6",
      defaultTo: "claude-sonnet-4.6",
      defaultEnabled: true,
    });
    expect(serviceBuiltinRedirects("copilot_subscription")[0]).toEqual({
      from: "claude-fable-5-2",
      defaultTo: "claude-fable-5.2",
      defaultEnabled: true,
    });
    expect(serviceBuiltinRedirects("copilot_subscription")).toContainEqual({
      from: "claude-haiku-5-5",
      defaultTo: "claude-haiku-5.5",
      defaultEnabled: true,
    });
    expect(serviceBuiltinRedirects("openai")).toEqual([]);
    expect(
      withClaudeCodeRedirects(
        "copilot_subscription",
        [kept],
        ["claude-fable-5.9"],
        [
          "claude-fable-5.9",
          "claude-fable-6.0",
          "claude-sonnet-4.6",
          "claude-sonnet-4",
          "gpt-5.4",
        ],
      ),
    ).toEqual([
      kept,
      { from: "claude-fable-6-0", to: "claude-fable-6.0", enabled: true },
    ]);
    expect(
      withClaudeCodeRedirects("openai", [], [], ["claude-fable-6.0"]),
    ).toEqual([]);
  });

  it("accepts sealed account credentials and still reads keystore ones", () => {
    const account = (credential_ref: string) =>
      parseService({
        id: "service_codex_personal",
        name: "Codex",
        kind: "codex_subscription",
        enabled: true,
        models: [],
        capabilities: [],
        subscription: {
          provider: "openai_codex",
          status: "connected",
          credential_ref,
        },
        created_at: createdAt,
        updated_at: createdAt,
      });
    expect(
      account("local://subscription/service_codex_personal").subscription
        ?.credential_ref,
    ).toBe("local://subscription/service_codex_personal");
    expect(
      account("keyring://astrlink/subscription/service_codex_personal")
        .subscription?.credential_ref,
    ).toBe("keyring://astrlink/subscription/service_codex_personal");
    expect(() => account("local://service/service_codex_personal")).toThrow(
      /credential_ref/,
    );
  });

  it("rejects a leftover disabled_models field", () => {
    expect(() =>
      parseService({
        id: "service_gateway",
        name: "new-api",
        kind: "newapi",
        enabled: true,
        models: ["gpt-5"],
        disabled_models: ["gpt-4o"],
        capabilities: [],
        http: {
          base_url: "https://gateway.example/v1",
          auth: { scheme: "bearer" },
          credential_ref: "local://service/service_gateway",
        },
        created_at: createdAt,
        updated_at: createdAt,
      }),
    ).toThrow(/disabled_models: unexpected field/);
  });

  it("accepts a saved-key hint only next to a stored credential", () => {
    const service = (http: Record<string, unknown>) => ({
      id: "service_gateway",
      name: "new-api",
      kind: "newapi",
      enabled: true,
      models: [],
      capabilities: [],
      http: {
        base_url: "https://gateway.example/v1",
        auth: { scheme: "bearer" },
        ...http,
      },
      created_at: createdAt,
      updated_at: createdAt,
    });
    expect(
      parseService(
        service({
          credential_ref: "local://service/service_gateway",
          credential_hint: "…wxyz",
        }),
      ).http?.credential_hint,
    ).toBe("…wxyz");
    expect(() => parseService(service({ credential_hint: "…wxyz" }))).toThrow(
      /credential_hint/,
    );
    expect(() =>
      parseService(
        service({
          credential_ref: "local://service/service_gateway",
          credential_hint: "sk-test-0123456789wxyz",
        }),
      ),
    ).toThrow(/credential_hint/);
  });

  it("reads a provider's privacy trust as a boolean Core omits when false", () => {
    const service = (extra: Record<string, unknown>) => ({
      id: "service_gateway",
      name: "new-api",
      kind: "newapi",
      enabled: true,
      models: [],
      capabilities: [],
      http: {
        base_url: "https://gateway.example/v1",
        auth: { scheme: "bearer" },
      },
      created_at: createdAt,
      updated_at: createdAt,
      ...extra,
    });
    expect(
      parseService(service({ privacy_trusted: true })).privacy_trusted,
    ).toBe(true);
    expect(
      Object.hasOwn(
        parseService(service({ privacy_trusted: false })),
        "privacy_trusted",
      ),
    ).toBe(false);
    expect(Object.hasOwn(parseService(service({})), "privacy_trusted")).toBe(
      false,
    );
    expect(() => parseService(service({ privacy_trusted: "yes" }))).toThrow(
      /privacy_trusted/,
    );
  });

  it("requires the connection variant selected by kind", () => {
    expect(() =>
      parseService({
        id: "service_wrong",
        name: "Wrong",
        kind: "codex_subscription",
        enabled: true,
        models: [],
        capabilities: [],
        http: {
          base_url: "https://example.com",
          auth: { scheme: "none" },
        },
        created_at: createdAt,
        updated_at: createdAt,
      }),
    ).toThrow(/requires only subscription/);
  });

  it("parses optional local conversion targets", () => {
    const service = parseService({
      id: "service_http",
      name: "HTTP",
      kind: "openai",
      enabled: true,
      models: [],
      capabilities: [
        {
          protocol: "anthropic.messages",
          mode: "native",
          streaming: true,
          convert_to: "openai.chat",
        },
      ],
      http: {
        base_url: "https://example.com",
        auth: { scheme: "none" },
      },
      created_at: createdAt,
      updated_at: createdAt,
    });
    expect(service.capabilities[0]).toEqual({
      protocol: "anthropic.messages",
      mode: "native",
      streaming: true,
      convert_to: "openai.chat",
    });
  });

  it("rejects retired capability-level model lists", () => {
    expect(() =>
      parseService({
        id: "service_http",
        name: "HTTP",
        kind: "openai",
        enabled: true,
        models: [],
        capabilities: [
          {
            protocol: "openai.responses",
            mode: "native",
            streaming: true,
            models: ["gpt-5"],
          },
        ],
        http: {
          base_url: "https://example.com",
          auth: { scheme: "none" },
        },
        created_at: createdAt,
        updated_at: createdAt,
      }),
    ).toThrow(/capabilities\[0\]\.models: unexpected field/);
  });

  it("parses service records with strong ETags", () => {
    const record = parseServiceRecord({
      service: {
        id: "service_codex_work",
        name: "Codex work",
        kind: "codex_subscription",
        enabled: true,
        models: [],
        capabilities: [],
        subscription: {
          provider: "openai_codex",
          status: "disconnected",
        },
        created_at: createdAt,
        updated_at: createdAt,
      },
      etag: `"sha256:${"a".repeat(64)}"`,
    });
    expect(record.service.id).toBe("service_codex_work");
  });

  it("parses bounded model probe results", () => {
    expect(
      parseServiceModelProbe({
        service_id: "service_gateway",
        protocol: "openai.models",
        model_ids: ["gpt-5", "gpt-4.1"],
      }),
    ).toEqual({
      service_id: "service_gateway",
      protocol: "openai.models",
      model_ids: ["gpt-5", "gpt-4.1"],
    });
    expect(() =>
      parseServiceModelProbe({
        protocol: "vendor.models",
        model_ids: [],
      }),
    ).toThrow(/unknown model discovery protocol/);
  });
});

describe("model upstream formats", () => {
  const service = (extra: Record<string, unknown>) => ({
    id: "service_gateway",
    name: "new-api",
    kind: "newapi",
    enabled: true,
    models: ["claude-opus-5-5", "gpt-5.5"],
    capabilities: [],
    http: {
      base_url: "https://gateway.example/v1",
      auth: { scheme: "bearer" },
    },
    created_at: createdAt,
    updated_at: createdAt,
    ...extra,
  });

  it("parses a provider's formats and omits an empty table", () => {
    expect(
      parseService(
        service({
          model_protocols: [
            { model: "claude-opus-5-5", protocol: "anthropic.messages" },
          ],
        }),
      ).model_protocols,
    ).toEqual([{ model: "claude-opus-5-5", protocol: "anthropic.messages" }]);
    for (const extra of [{ model_protocols: [] }, {}]) {
      expect(
        Object.hasOwn(parseService(service(extra)), "model_protocols"),
      ).toBe(false);
    }
  });

  it("rejects malformed formats", () => {
    for (const [modelProtocols, message] of [
      ["anthropic.messages", /model_protocols: expected an array/],
      [
        [{ model: "a", protocol: "openai.chat", enabled: true }],
        /model_protocols\[0\]\.enabled: unexpected field/,
      ],
      [[{ model: "a" }], /model_protocols\[0\]\.protocol: missing field/],
      [
        [{ model: "a", protocol: "openai.embeddings" }],
        /model_protocols\[0\]\.protocol: unknown upstream format/,
      ],
      [[{ model: "", protocol: "openai.chat" }], /model_protocols\[0\]\.model/],
      [[{ model: 7, protocol: "openai.chat" }], /model_protocols\[0\]\.model/],
      [
        [
          { model: "a", protocol: "openai.chat" },
          { model: "a", protocol: "openai.responses" },
        ],
        /model_protocols\[1\]\.model: duplicate model/,
      ],
      [
        Array.from({ length: 2_001 }, (_, index) => ({
          model: `model-${index}`,
          protocol: "openai.chat",
        })),
        /at most 2000 items/,
      ],
    ] as const) {
      expect(() =>
        parseService(service({ model_protocols: modelProtocols })),
      ).toThrow(message);
    }
  });

  it("parses the formats a fetched model list names", () => {
    expect(
      parseServiceModelProbe({
        protocol: "openai.models",
        model_ids: ["claude-opus-5-5", "gpt-5.5"],
        model_protocols: [
          { model: "claude-opus-5-5", protocol: "anthropic.messages" },
        ],
      }),
    ).toEqual({
      protocol: "openai.models",
      model_ids: ["claude-opus-5-5", "gpt-5.5"],
      model_protocols: [
        { model: "claude-opus-5-5", protocol: "anthropic.messages" },
      ],
    });
    expect(
      parseServiceModelProbe({
        protocol: "openai.models",
        model_ids: [],
        model_protocols: [],
      }),
    ).toEqual({ protocol: "openai.models", model_ids: [] });
    expect(() =>
      parseServiceModelProbe({
        protocol: "openai.models",
        model_ids: ["a"],
        model_protocols: [{ model: "a", protocol: "rerank" }],
      }),
    ).toThrow(/model_protocols\[0\]\.protocol: unknown upstream format/);
  });

  it("lists the formats each kind can pin", () => {
    expect(Object.values(modelFormatLabels)).toEqual([
      "Responses",
      "Messages",
      "Chat",
      "Gemini",
    ]);
    expect(serviceModelFormats("newapi")).toEqual([
      "openai.responses",
      "anthropic.messages",
      "openai.chat",
      "google.generate_content",
    ]);
    expect(serviceModelFormats("copilot_subscription")).toEqual([
      "openai.responses",
      "anthropic.messages",
      "openai.chat",
    ]);
    expect(serviceModelFormats("grok_subscription")).toEqual([
      "openai.responses",
      "openai.chat",
    ]);
    expect(serviceModelFormats("codex_subscription")).toEqual([
      "openai.responses",
    ]);
    expect(serviceModelFormats("antigravity_subscription")).toEqual([
      "google.generate_content",
    ]);
  });

  it("mirrors Core's built-in format table", () => {
    for (const [kind, model, format] of [
      ["opencode_go", "gemini-4-argon-contributor", "google.generate_content"],
      ["opencode_go", "GPT-5.5", "openai.responses"],
      ["opencode_go", "muse-spark-1", "openai.responses"],
      ["opencode_go", "minimax-m3", "anthropic.messages"],
      ["opencode_go", "glm-5.3", "openai.chat"],
      ["opencode_zen", "minimax-m3", "openai.chat"],
      ["opencode_zen", "qwen3-coder", "anthropic.messages"],
      ["opencode_zen", "union-alpha", "anthropic.messages"],
      ["opencode_zen", "grok-5", "openai.responses"],
      ["copilot_subscription", "claude-sonnet-5.5", "anthropic.messages"],
      ["copilot_subscription", "gpt-5.5", "openai.responses"],
      ["copilot_subscription", "gpt-4.1-codex", "openai.responses"],
      ["copilot_subscription", "o4-mini", "openai.responses"],
      ["copilot_subscription", "gpt-4.1", "openai.chat"],
      ["droid_subscription", "claude-opus-5-5", "anthropic.messages"],
      ["droid_subscription", "minimax-m2.5", "anthropic.messages"],
      ["droid_subscription", "gpt-5.5", "openai.responses"],
      ["droid_subscription", "glm-5.3", "openai.chat"],
      ["droid_subscription", "deepseek-v4.1-flash-1017", "openai.chat"],
      ["droid_subscription", "deepseek-v4.1-flash-1214", "openai.chat"],
      ["droid_subscription", "deepseek-v4.1-flash", "openai.chat"],
      ["droid_subscription", "beam-1.0", "openai.chat"],
      ["droid_subscription", "muse-spark-1.2", "openai.chat"],
      ["droid_subscription", " Muse-Spark-1.3 ", "openai.responses"],
      ["droid_subscription", "ergo-1.0", "openai.responses"],
      ["droid_subscription", "grok-future", "openai.responses"],
      ["droid_subscription", "minimax-m2.9", "anthropic.messages"],
      ["droid_subscription", "minimax-m20", "openai.chat"],
      ["droid_subscription", "manual", "openai.chat"],
      ["newapi", "gemini-3.1-pro", undefined],
      ["codex_subscription", "gpt-5.5", undefined],
    ] as const) {
      expect(serviceBuiltinModelProtocol(kind, model), `${kind} ${model}`).toBe(
        format,
      );
    }
  });

  it("uses every Droid route, including models hidden from discovery", () => {
    for (const { id, protocol } of droidCatalog.models) {
      expect(serviceBuiltinModelProtocol("droid_subscription", id), id).toBe(
        protocol,
      );
    }
  });

  it("sets, clears and prunes entries sorted by model", () => {
    const entries = withModelProtocols([], ["b", "a"], "openai.chat");
    expect(entries).toEqual([
      { model: "a", protocol: "openai.chat" },
      { model: "b", protocol: "openai.chat" },
    ]);
    expect(
      withModelProtocols(entries, ["b"], "google.generate_content"),
    ).toEqual([
      { model: "a", protocol: "openai.chat" },
      { model: "b", protocol: "google.generate_content" },
    ]);
    expect(withModelProtocols(entries, ["a"], null)).toEqual([
      { model: "b", protocol: "openai.chat" },
    ]);
    expect(pruneModelProtocols(entries, ["b", "c"])).toEqual([
      { model: "b", protocol: "openai.chat" },
    ]);
    expect(sameModelProtocols(entries, [...entries].reverse())).toBe(true);
    expect(
      sameModelProtocols(
        entries,
        withModelProtocols(entries, ["a"], "openai.responses"),
      ),
    ).toBe(false);
    expect(sameModelProtocols(entries, entries.slice(1))).toBe(false);
  });

  it("fills fetched formats for newly listed models only", () => {
    expect(
      withDiscoveredModelProtocols(
        "newapi",
        [{ model: "pinned", protocol: "openai.responses" }],
        ["listed"],
        ["fresh", "listed", "pinned"],
        [
          { model: "listed", protocol: "openai.chat" },
          { model: "pinned", protocol: "openai.chat" },
          { model: "fresh", protocol: "anthropic.messages" },
          { model: "unlisted", protocol: "openai.chat" },
        ],
      ),
    ).toEqual([
      { model: "fresh", protocol: "anthropic.messages" },
      { model: "pinned", protocol: "openai.responses" },
    ]);
    // Copilot has no Gemini format, and its Claude models already use Messages.
    expect(
      withDiscoveredModelProtocols(
        "copilot_subscription",
        [],
        [],
        ["claude-sonnet-5.5", "gemini-3.1-pro", "gpt-4.1"],
        [
          { model: "gemini-3.1-pro", protocol: "google.generate_content" },
          { model: "claude-sonnet-5.5", protocol: "anthropic.messages" },
          { model: "gpt-4.1", protocol: "openai.responses" },
        ],
      ),
    ).toEqual([{ model: "gpt-4.1", protocol: "openai.responses" }]);
  });
});

describe("hasPlanUsage", () => {
  it("covers connected subscriptions and API-key services with a quota route", () => {
    const http = {
      base_url: "https://api.kimi.com/coding",
      auth: { scheme: "bearer" as const },
    };
    expect(hasPlanUsage({ kind: "kimi_coding", http })).toBe(true);
    expect(hasPlanUsage({ kind: "glm_coding", http })).toBe(true);
    expect(hasPlanUsage({ kind: "minimax_coding", http })).toBe(true);
    expect(hasPlanUsage({ kind: "opencode_go", http })).toBe(true);
    expect(hasPlanUsage({ kind: "opencode_zen", http })).toBe(false);
    expect(hasPlanUsage({ kind: "newapi", http })).toBe(true);
    expect(hasPlanUsage({ kind: "openai_compatible", http })).toBe(false);
    expect(hasPlanUsage({ kind: "kimi_coding" })).toBe(false);
    expect(
      hasPlanUsage({
        kind: "claude_subscription",
        subscription: { status: "connected" },
      }),
    ).toBe(true);
    expect(
      hasPlanUsage({
        kind: "codex_subscription",
        subscription: { status: "disconnected" },
      }),
    ).toBe(false);
  });
});

function claudeService(subscription: Record<string, unknown>) {
  return {
    id: "service_claude_personal",
    name: "Claude personal",
    kind: "claude_subscription",
    enabled: true,
    models: [],
    capabilities: [
      { protocol: "anthropic.messages", mode: "native", streaming: true },
    ],
    subscription: {
      provider: "claude_code",
      status: "connected",
      ...subscription,
    },
    created_at: createdAt,
    updated_at: createdAt,
  };
}

describe("subscription risk", () => {
  const now = new Date("2026-07-28T12:30:00Z");

  it("parses suspended and cooling risks", () => {
    const suspended = parseService(
      claudeService({
        risk: {
          state: "suspended",
          code: "organization_disabled",
          message: "This organization has been disabled.",
          http_status: 403,
          observed_at: createdAt,
          occurrences: 2,
        },
      }),
    );
    expect(suspended.subscription?.risk).toEqual({
      state: "suspended",
      code: "organization_disabled",
      message: "This organization has been disabled.",
      http_status: 403,
      observed_at: createdAt,
      occurrences: 2,
    });

    const cooling = parseService(
      claudeService({
        risk: {
          state: "cooling",
          code: "rate_limit_5h",
          observed_at: createdAt,
          paused_until: "2026-07-28T15:00:00Z",
        },
      }),
    );
    expect(cooling.subscription?.risk?.paused_until).toBe(
      "2026-07-28T15:00:00Z",
    );
  });

  it("rejects malformed risks", () => {
    const base = {
      state: "suspended",
      code: "account_deactivated",
      observed_at: createdAt,
    };
    for (const [risk, message] of [
      [{ ...base, extra: true }, /risk\.extra: unexpected field/],
      [{ ...base, state: "banned" }, /risk\.state: unknown risk state/],
      [{ state: "suspended", observed_at: createdAt }, /risk\.code: missing/],
      [{ ...base, code: "Bad-Code" }, /risk\.code: invalid risk code/],
      [{ ...base, observed_at: "yesterday" }, /risk\.observed_at/],
      [
        { ...base, paused_until: "2026-07-28T15:00:00Z" },
        /only cooling may set paused_until/,
      ],
      [{ ...base, state: "cooling" }, /risk\.paused_until/],
      [{ ...base, http_status: 99 }, /risk\.http_status/],
      [{ ...base, http_status: 403.5 }, /risk\.http_status/],
      [{ ...base, occurrences: 0 }, /risk\.occurrences/],
      [{ ...base, message: "x".repeat(241) }, /risk\.message/],
      [
        { ...base, message: `Bearer ${"a".repeat(24)}` },
        /must not contain credential material/,
      ],
    ] as const) {
      expect(() => parseService(claudeService({ risk }))).toThrow(message);
    }
  });

  it("treats an elapsed cooling risk as inactive", () => {
    const cooling = (pausedUntil: string) =>
      parseService(
        claudeService({
          risk: {
            state: "cooling",
            code: "forbidden",
            observed_at: createdAt,
            paused_until: pausedUntil,
          },
        }),
      );
    expect(activeServiceRisk(cooling("2026-07-28T13:00:00Z"), now)?.code).toBe(
      "forbidden",
    );
    expect(
      activeServiceRisk(cooling("2026-07-28T12:30:00Z"), now),
    ).toBeUndefined();
    const suspended = parseService(
      claudeService({
        risk: {
          state: "suspended",
          code: "repeated_forbidden",
          observed_at: createdAt,
        },
      }),
    );
    expect(activeServiceRisk(suspended, now)?.state).toBe("suspended");
    expect(activeServiceRisk(parseService(claudeService({})), now)).toBe(
      undefined,
    );
  });

  it("labels known and unknown risk codes", () => {
    expect(subscriptionRiskLabel("organization_disabled", "suspended")).toBe(
      "组织已被上游停用",
    );
    expect(subscriptionRiskLabel("rate_limit_7d", "cooling")).toBe(
      "已达 7 天用量上限",
    );
    expect(subscriptionRiskLabel("brand_new_signal", "suspended")).toBe(
      "上游风控已暂停此账号",
    );
    expect(subscriptionRiskLabel("brand_new_signal", "cooling")).toBe(
      "上游暂时限制了此账号",
    );
    expect(subscriptionRiskLabel(undefined, "cleared")).toBe("已恢复调度");
  });

  it("adds the active risk and the reauthorization reason to the status label", () => {
    const suspended = parseService(
      claudeService({
        risk: {
          state: "suspended",
          code: "oauth_not_allowed",
          observed_at: createdAt,
        },
      }),
    );
    expect(serviceStatusLabel(suspended, now)).toBe(
      "已连接 · 上游不允许此账号通过 OAuth 访问",
    );

    const expired = parseService(
      claudeService({
        status: "needs_reauth",
        last_error: {
          code: "refresh_failed",
          message: "Refresh token was revoked.",
        },
      }),
    );
    expect(serviceStatusLabel(expired, now)).toBe(
      "需要重新登录：Refresh token was revoked.",
    );
    expect(
      serviceStatusLabel(
        parseService(
          claudeService({
            status: "error",
            last_error: { code: "upstream_error", message: "boom" },
          }),
        ),
        now,
      ),
    ).toBe("连接异常");
  });
});

describe("parseSubscriptionRiskEvents", () => {
  const event = {
    id: 7,
    service_id: "service_claude_personal",
    kind: "suspended",
    code: "organization_disabled",
    message: "This organization has been disabled.",
    http_status: 403,
    observed_at: createdAt,
  };

  it("parses a newest-first event page for one service", () => {
    expect(
      parseSubscriptionRiskEvents(
        {
          items: [
            {
              id: 8,
              service_id: "service_claude_personal",
              kind: "cleared",
              observed_at: "2026-07-28T13:00:00Z",
            },
            event,
            {
              id: 6,
              service_id: "service_claude_personal",
              kind: "cooling",
              code: "rate_limit_5h",
              observed_at: "2026-07-28T11:00:00Z",
              paused_until: "2026-07-28T16:00:00Z",
            },
          ],
        },
        "service_claude_personal",
      ).map((item) => item.kind),
    ).toEqual(["cleared", "suspended", "cooling"]);
  });

  it("rejects malformed events and events of another service", () => {
    for (const [value, message] of [
      [{ items: [event], next_cursor: null }, /\$\.next_cursor/],
      [{ items: [{ ...event, id: 0 }] }, /items\[0\]\.id/],
      [{ items: [{ ...event, id: "7" }] }, /items\[0\]\.id/],
      [{ items: [{ ...event, kind: "banned" }] }, /unknown risk event kind/],
      [{ items: [{ ...event, service_id: "Bad" }] }, /service_id/],
      [{ items: [{ ...event, extra: 1 }] }, /unexpected field/],
      [
        { items: [{ ...event, service_id: "service_other" }] },
        /belongs to another service/,
      ],
      [{ items: Array.from({ length: 51 }, () => event) }, /at most 50/],
    ] as const) {
      expect(() =>
        parseSubscriptionRiskEvents(value, "service_claude_personal"),
      ).toThrow(message);
    }
  });
});

describe("bestConversionTarget", () => {
  const edges = [
    {
      from: "openai.chat",
      to: "anthropic.messages",
      quality: "good" as const,
      streaming: true,
    },
    {
      from: "openai.chat",
      to: "google.generate_content",
      quality: "fair" as const,
      streaming: true,
    },
    {
      from: "openai.chat",
      to: "openai.responses",
      quality: "fair" as const,
      streaming: true,
    },
  ];
  it.each([
    {
      name: "quality before target order",
      upstream: ["openai.responses", "anthropic.messages"],
      edges,
      available: true,
      expected: "anthropic.messages",
    },
    {
      name: "fixed order breaks fair ties",
      upstream: ["google.generate_content", "openai.responses"],
      edges,
      available: true,
      expected: "openai.responses",
    },
    {
      name: "fixed order breaks good ties",
      upstream: [
        "google.generate_content",
        "openai.responses",
        "anthropic.messages",
      ],
      edges: edges.map((edge) => ({ ...edge, quality: "good" as const })),
      available: true,
      expected: "openai.responses",
    },
    {
      name: "discouraged excluded",
      upstream: ["anthropic.messages"],
      edges: [{ ...edges[0], quality: "discouraged" as const }],
      available: true,
      expected: undefined,
    },
    {
      name: "unadvertised edge excluded",
      upstream: ["openai.responses"],
      edges: [edges[0]],
      available: true,
      expected: undefined,
    },
    {
      name: "target must be upstream",
      upstream: ["openai.models"],
      edges,
      available: true,
      expected: undefined,
    },
    {
      name: "unavailable engine",
      upstream: ["anthropic.messages"],
      edges,
      available: false,
      expected: undefined,
    },
    {
      name: "wrong source excluded",
      upstream: ["anthropic.messages"],
      edges: [{ ...edges[0], from: "openai.responses" }],
      available: true,
      expected: undefined,
    },
  ])("$name", ({ upstream, edges, available, expected }) => {
    expect(
      bestConversionTarget("openai.chat", upstream, { available, edges }),
    ).toBe(expected);
  });
  it("does not infer edges without a snapshot", () => {
    expect(
      bestConversionTarget("openai.chat", ["openai.responses"], null),
    ).toBeUndefined();
    expect(
      bestConversionTarget("openai.chat", ["openai.responses"]),
    ).toBeUndefined();
  });
});
