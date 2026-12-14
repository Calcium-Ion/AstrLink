import { describe, expect, it } from "vitest";

import {
  newAPIChannelConnectionFilledFields,
  nextNameForNewAPIChannelConnection,
  parseNewAPIChannelConnection,
} from "./newapi-connection-model";

describe("parseNewAPIChannelConnection", () => {
  it("parses a standard New API channel connection payload", () => {
    expect(
      parseNewAPIChannelConnection(
        '{"_type":"newapi_channel_conn","key":"sk-xxx","url":"https://www.nekoapi.com"}',
      ),
    ).toEqual({
      matched: true,
      ok: true,
      connection: {
        url: "https://www.nekoapi.com",
        host: "www.nekoapi.com",
        key: "sk-xxx",
      },
    });
  });

  it("trims whitespace, strips trailing slashes, and preserves paths and ports", () => {
    expect(
      parseNewAPIChannelConnection(`
        {
          "_type": "newapi_channel_conn",
          "url": "  https://api.example.com:8443/proxy/v1///  ",
          "key": "  sk-live-123  ",
          "name": "  Neko Gateway  ",
          "extra": true
        }
      `),
    ).toEqual({
      matched: true,
      ok: true,
      connection: {
        url: "https://api.example.com:8443/proxy/v1",
        host: "api.example.com:8443",
        key: "sk-live-123",
        name: "Neko Gateway",
      },
    });

    expect(
      parseNewAPIChannelConnection(
        '{"_type":"newapi_channel_conn","url":"http://127.0.0.1:3000/","key":"sk-local"}',
      ),
    ).toEqual({
      matched: true,
      ok: true,
      connection: {
        url: "http://127.0.0.1:3000",
        host: "127.0.0.1:3000",
        key: "sk-local",
      },
    });
  });

  it("accepts partial payloads that carry only url or only key", () => {
    expect(
      parseNewAPIChannelConnection(
        '{"_type":"newapi_channel_conn","url":"https://www.nekoapi.com","key":""}',
      ),
    ).toEqual({
      matched: true,
      ok: true,
      connection: {
        url: "https://www.nekoapi.com",
        host: "www.nekoapi.com",
      },
    });

    expect(
      parseNewAPIChannelConnection(
        '{"_type":"newapi_channel_conn","key":"sk-only"}',
      ),
    ).toEqual({
      matched: true,
      ok: true,
      connection: {
        key: "sk-only",
      },
    });
  });

  it("ignores optional invalid or overly long name without rejecting url and key", () => {
    expect(
      parseNewAPIChannelConnection(
        JSON.stringify({
          _type: "newapi_channel_conn",
          url: "https://www.nekoapi.com",
          key: "sk-xxx",
          name: "bad\nname",
        }),
      ),
    ).toEqual({
      matched: true,
      ok: true,
      connection: {
        url: "https://www.nekoapi.com",
        host: "www.nekoapi.com",
        key: "sk-xxx",
      },
    });

    expect(
      parseNewAPIChannelConnection(
        JSON.stringify({
          _type: "newapi_channel_conn",
          url: "https://www.nekoapi.com",
          key: "sk-xxx",
          name: "a".repeat(129),
        }),
      ),
    ).toEqual({
      matched: true,
      ok: true,
      connection: {
        url: "https://www.nekoapi.com",
        host: "www.nekoapi.com",
        key: "sk-xxx",
      },
    });
  });

  it("does not match ordinary text or unrelated JSON", () => {
    for (const sample of [
      "",
      "   ",
      "https://www.nekoapi.com",
      "sk-123456",
      '{"_type":"newapi_channel_conn"',
      '["newapi_channel_conn"]',
      '"newapi_channel_conn"',
      '{"type":"service_account","project_id":"demo"}',
      '{"_type":"other_type","url":"https://www.nekoapi.com","key":"sk-xxx"}',
    ]) {
      expect(parseNewAPIChannelConnection(sample), sample).toEqual({
        matched: false,
      });
    }
  });

  it("rejects malformed or disallowed URLs inside a matched payload", () => {
    for (const url of [
      "not-a-url",
      "ftp://www.nekoapi.com",
      "javascript:alert(1)",
      "https://user:pass@www.nekoapi.com",
      "https://www.nekoapi.com?a=1",
      "https://www.nekoapi.com?",
      "https://www.nekoapi.com#frag",
      "https://www.nekoapi.com#",
      "https://www.nekoapi.com/\nfoo",
      123,
    ]) {
      expect(
        parseNewAPIChannelConnection(
          JSON.stringify({
            _type: "newapi_channel_conn",
            url,
            key: "sk-xxx",
          }),
        ),
        String(url),
      ).toEqual({ matched: true, ok: false, reason: "invalid_url" });
    }
  });

  it("rejects invalid keys, empty payloads, and overlong fields", () => {
    expect(
      parseNewAPIChannelConnection(
        JSON.stringify({
          _type: "newapi_channel_conn",
          url: "https://www.nekoapi.com",
          key: "sk-line1\nsk-line2",
        }),
      ),
    ).toEqual({ matched: true, ok: false, reason: "invalid_key" });

    expect(
      parseNewAPIChannelConnection(
        JSON.stringify({
          _type: "newapi_channel_conn",
          url: "https://www.nekoapi.com",
          key: 42,
        }),
      ),
    ).toEqual({ matched: true, ok: false, reason: "invalid_key" });

    expect(
      parseNewAPIChannelConnection(
        '{"_type":"newapi_channel_conn","url":"  ","key":""}',
      ),
    ).toEqual({ matched: true, ok: false, reason: "empty" });

    expect(
      parseNewAPIChannelConnection(
        JSON.stringify({
          _type: "newapi_channel_conn",
          url: `https://example.com/${"a".repeat(2050)}`,
          key: "sk-xxx",
        }),
      ),
    ).toEqual({ matched: true, ok: false, reason: "too_long" });

    expect(
      parseNewAPIChannelConnection(
        JSON.stringify({
          _type: "newapi_channel_conn",
          url: "https://www.nekoapi.com",
          key: "k".repeat(16_385),
        }),
      ),
    ).toEqual({ matched: true, ok: false, reason: "too_long" });
  });
});

describe("nextNameForNewAPIChannelConnection", () => {
  it("fills the host when the current name is empty, default, or the previous host", () => {
    const connection = {
      url: "https://www.nekoapi.com",
      host: "www.nekoapi.com",
      key: "sk-xxx",
    };

    expect(
      nextNameForNewAPIChannelConnection({
        allowAutoName: true,
        connection,
        currentBaseURL: "",
        currentName: "",
        defaultName: "New API",
      }),
    ).toBe("www.nekoapi.com");

    expect(
      nextNameForNewAPIChannelConnection({
        allowAutoName: true,
        connection,
        currentBaseURL: "",
        currentName: "New API",
        defaultName: "New API",
      }),
    ).toBe("www.nekoapi.com");

    expect(
      nextNameForNewAPIChannelConnection({
        allowAutoName: true,
        connection: {
          url: "https://api.other.example",
          host: "api.other.example",
          key: "sk-yyy",
        },
        currentBaseURL: "https://www.nekoapi.com",
        currentName: "www.nekoapi.com",
        defaultName: "New API",
      }),
    ).toBe("api.other.example");
  });

  it("prefers an explicit name over the host, and preserves custom or edited names", () => {
    expect(
      nextNameForNewAPIChannelConnection({
        allowAutoName: true,
        connection: {
          url: "https://www.nekoapi.com",
          host: "www.nekoapi.com",
          name: "NekoAPI",
          key: "sk-xxx",
        },
        currentBaseURL: "",
        currentName: "New API",
        defaultName: "New API",
      }),
    ).toBe("NekoAPI");

    expect(
      nextNameForNewAPIChannelConnection({
        allowAutoName: true,
        connection: {
          url: "https://www.nekoapi.com",
          host: "www.nekoapi.com",
          key: "sk-xxx",
        },
        currentBaseURL: "",
        currentName: "My Gateway",
        defaultName: "New API",
      }),
    ).toBe("My Gateway");

    expect(
      nextNameForNewAPIChannelConnection({
        allowAutoName: false,
        connection: {
          url: "https://www.nekoapi.com",
          host: "www.nekoapi.com",
          key: "sk-xxx",
        },
        currentBaseURL: "",
        currentName: "New API",
        defaultName: "New API",
      }),
    ).toBe("New API");
  });

  it("reports which fields a connection payload supplied", () => {
    expect(
      newAPIChannelConnectionFilledFields({
        url: "https://www.nekoapi.com",
        host: "www.nekoapi.com",
        key: "sk-xxx",
      }),
    ).toBe("both");
    expect(
      newAPIChannelConnectionFilledFields({
        url: "https://www.nekoapi.com",
        host: "www.nekoapi.com",
      }),
    ).toBe("url");
    expect(newAPIChannelConnectionFilledFields({ key: "sk-xxx" })).toBe("key");
  });
});
