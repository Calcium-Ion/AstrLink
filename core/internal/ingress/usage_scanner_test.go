package ingress

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/pricing"
)

func intPtr(value int) *int { return &value }

func TestUsageScannerCompactsBatchesWithoutLosingSplitLines(t *testing.T) {
	stream := []byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_split\"}}\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"你好\"}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_split\",\"usage\":{\"input_tokens\":3,\"output_tokens\":5,\"total_tokens\":8}}}\n\ndata: [DONE]\n\n")
	for _, size := range []int{1, 7, 64, len(stream)} {
		scanner := newUsageScanner(contract.ProtocolOpenAIResponses, true)
		for start := 0; start < len(stream); start += size {
			scanner.observe(stream[start:min(start+size, len(stream))])
		}
		if usage := scanner.Usage(); usage == nil || usage.TotalTokens != 8 || scanner.OutputID() != "resp_split" || !scanner.complete {
			t.Fatalf("chunk size=%d usage=%+v id=%s complete=%v", size, usage, scanner.OutputID(), scanner.complete)
		}
	}
}

func BenchmarkUsageScannerStreamingBatch(b *testing.B) {
	frame := []byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"some generated text\"}\n\n")
	chunk := bytes.Repeat(frame, 32768/len(frame))
	b.SetBytes(int64(len(chunk)))
	b.ReportAllocs()
	for b.Loop() {
		newUsageScanner(contract.ProtocolOpenAIResponses, true).observe(chunk)
	}
}

func TestUsageScannerProtocols(t *testing.T) {
	tests := []struct {
		name      string
		protocol  contract.ProtocolID
		streaming bool
		chunks    []string
		want      *contract.Usage
	}{
		{
			name:     "openai responses non-streaming",
			protocol: contract.ProtocolOpenAIResponses,
			chunks:   []string{`{"id":"resp_out","usage":{"input_tokens":3,"output_tokens":5,"total_tokens":8}}`},
			want:     &contract.Usage{InputTokens: 3, OutputTokens: 5, TotalTokens: 8},
		},
		{
			name:     "openai responses input_tokens_details cached",
			protocol: contract.ProtocolOpenAIResponses,
			chunks: []string{
				`{"id":"r","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":4}}}`,
			},
			want: &contract.Usage{
				InputTokens: 10, OutputTokens: 2, TotalTokens: 12,
				CacheReadTokens: intPtr(4),
			},
		},
		{
			name:     "openai responses top-level cached_input_tokens fallback",
			protocol: contract.ProtocolOpenAIResponses,
			chunks: []string{
				`{"id":"r","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"cached_input_tokens":3}}`,
			},
			want: &contract.Usage{
				InputTokens: 10, OutputTokens: 2, TotalTokens: 12,
				CacheReadTokens: intPtr(3),
			},
		},
		{
			name:      "openai responses sse completed event",
			protocol:  contract.ProtocolOpenAIResponses,
			streaming: true,
			chunks: []string{
				"event: response.created\ndata: {\"type\":\"response.created\"}\n\n",
				"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":2,\"total_tokens\":3}}}\n",
			},
			want: &contract.Usage{InputTokens: 1, OutputTokens: 2, TotalTokens: 3},
		},
		{
			name:      "openai responses sse incomplete event",
			protocol:  contract.ProtocolOpenAIResponses,
			streaming: true,
			chunks: []string{
				"data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"usage\":{\"input_tokens\":7,\"output_tokens\":64,\"total_tokens\":71}}}\n",
			},
			want: &contract.Usage{InputTokens: 7, OutputTokens: 64, TotalTokens: 71},
		},
		{
			name:      "chat sse last usage-bearing chunk wins",
			protocol:  contract.ProtocolOpenAIChat,
			streaming: true,
			chunks: []string{
				"data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n",
				"data: {\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":6,\"total_tokens\":10}}\n",
				"data: [DONE]\n",
			},
			want: &contract.Usage{InputTokens: 4, OutputTokens: 6, TotalTokens: 10},
		},
		{
			name:     "chat prompt_tokens_details cached",
			protocol: contract.ProtocolOpenAIChat,
			chunks: []string{
				`{"id":"c","usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25,"prompt_tokens_details":{"cached_tokens":8}}}`,
			},
			want: &contract.Usage{
				InputTokens: 20, OutputTokens: 5, TotalTokens: 25,
				CacheReadTokens: intPtr(8),
			},
		},
		{
			name:      "openai responses sse cache writes by ttl",
			protocol:  contract.ProtocolOpenAIResponses,
			streaming: true,
			chunks: []string{
				"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":100,\"output_tokens\":5,\"total_tokens\":105,\"input_tokens_details\":{\"cached_tokens\":40,\"cache_write_tokens\":30,\"cache_write_tokens_details\":{\"ttl_30m_tokens\":20,\"ttl_12h_tokens\":10}}}}}\n",
			},
			want: &contract.Usage{
				InputTokens: 100, OutputTokens: 5, TotalTokens: 105,
				CacheReadTokens: intPtr(40), CacheWriteTokens: intPtr(30), CacheWrite12hTokens: intPtr(10),
			},
		},
		{
			name:     "chat prompt_tokens_details cache writes by ttl",
			protocol: contract.ProtocolOpenAIChat,
			chunks: []string{
				`{"id":"c","usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25,"prompt_tokens_details":{"cached_tokens":8,"cache_write_tokens":6,"cache_write_tokens_details":{"ttl_30m_tokens":2,"ttl_12h_tokens":4}}}}`,
			},
			want: &contract.Usage{
				InputTokens: 20, OutputTokens: 5, TotalTokens: 25,
				CacheReadTokens: intPtr(8), CacheWriteTokens: intPtr(6), CacheWrite12hTokens: intPtr(4),
			},
		},
		{
			name:     "openai responses cache writes without ttl split",
			protocol: contract.ProtocolOpenAIResponses,
			chunks: []string{
				`{"id":"r","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":7}}}`,
			},
			want: &contract.Usage{
				InputTokens: 10, OutputTokens: 2, TotalTokens: 12,
				CacheReadTokens: intPtr(0), CacheWriteTokens: intPtr(7),
			},
		},
		{
			name:      "anthropic output usage is cumulative",
			protocol:  contract.ProtocolAnthropicMessages,
			streaming: true,
			chunks: []string{
				"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":11}}}\n",
				"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":2}}\n",
				"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n",
			},
			want: &contract.Usage{InputTokens: 11, OutputTokens: 3, TotalTokens: 14},
		},
		{
			name:      "anthropic stream normalizes cache into input",
			protocol:  contract.ProtocolAnthropicMessages,
			streaming: true,
			chunks: []string{
				"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":50,\"cache_read_input_tokens\":100,\"cache_creation_input_tokens\":20}}}\n",
				"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":7}}\n",
			},
			want: &contract.Usage{
				InputTokens: 170, OutputTokens: 7, TotalTokens: 177,
				CacheReadTokens:  intPtr(100),
				CacheWriteTokens: intPtr(20),
			},
		},
		{
			name:     "anthropic non-stream normalizes cache into input",
			protocol: contract.ProtocolAnthropicMessages,
			chunks: []string{
				`{"id":"m","type":"message","usage":{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":1,"cache_creation_input_tokens":1}}`,
			},
			want: &contract.Usage{
				InputTokens: 7, OutputTokens: 2, TotalTokens: 9,
				CacheReadTokens:  intPtr(1),
				CacheWriteTokens: intPtr(1),
			},
		},
		{
			name:      "gemini last usageMetadata wins",
			protocol:  contract.ProtocolGoogleGenerateContent,
			streaming: true,
			chunks: []string{
				"data: {\"usageMetadata\":{\"promptTokenCount\":1,\"candidatesTokenCount\":1,\"totalTokenCount\":2}}\n",
				"data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":9,\"candidatesTokenCount\":7,\"totalTokenCount\":16}}\n",
			},
			want: &contract.Usage{InputTokens: 9, OutputTokens: 7, TotalTokens: 16, CacheReadTokens: intPtr(0)},
		},
		{
			name:     "gemini omitted cache count is a miss",
			protocol: contract.ProtocolGoogleGenerateContent,
			chunks:   []string{`{"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":4,"totalTokenCount":34}}`},
			want:     &contract.Usage{InputTokens: 30, OutputTokens: 4, TotalTokens: 34, CacheReadTokens: intPtr(0)},
		},
		{
			name:     "gemini explicit zero cache count",
			protocol: contract.ProtocolGoogleGenerateContent,
			chunks:   []string{`{"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":4,"totalTokenCount":34,"cachedContentTokenCount":0}}`},
			want:     &contract.Usage{InputTokens: 30, OutputTokens: 4, TotalTokens: 34, CacheReadTokens: intPtr(0)},
		},
		{
			name:     "gemini partial usage is not a cache sample",
			protocol: contract.ProtocolGoogleGenerateContent,
			chunks:   []string{`{"usageMetadata":{"promptTokenCount":30}}`},
			want:     nil,
		},
		{
			name:     "gemini cachedContentTokenCount",
			protocol: contract.ProtocolGoogleGenerateContent,
			chunks: []string{
				`{"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":4,"totalTokenCount":34,"cachedContentTokenCount":12}}`,
			},
			want: &contract.Usage{
				InputTokens: 30, OutputTokens: 4, TotalTokens: 34,
				CacheReadTokens: intPtr(12),
			},
		},
		{
			name:     "embeddings prompt tokens only",
			protocol: contract.ProtocolOpenAIEmbeddings,
			chunks:   []string{`{"object":"list","data":[],"usage":{"prompt_tokens":8,"total_tokens":8}}`},
			want:     &contract.Usage{InputTokens: 8, OutputTokens: 0, TotalTokens: 8},
		},
		{
			name:     "rerank total tokens only",
			protocol: contract.ProtocolRerank,
			chunks:   []string{`{"results":[],"usage":{"total_tokens":12}}`},
			want:     &contract.Usage{InputTokens: 12, OutputTokens: 0, TotalTokens: 12},
		},
		{
			name:     "rerank without usage yields null",
			protocol: contract.ProtocolRerank,
			chunks:   []string{`{"results":[]}`},
			want:     nil,
		},
		{
			name:     "absent usage yields null",
			protocol: contract.ProtocolOpenAIChat,
			chunks:   []string{`{"id":"c","choices":[]}`},
			want:     nil,
		},
		{
			name:      "sse split across chunks mid-token",
			protocol:  contract.ProtocolOpenAIChat,
			streaming: true,
			chunks: []string{
				"data: {\"usage\":{\"prompt_tokens\":2,\"comple",
				"tion_tokens\":3,\"total_tok",
				"ens\":5}}\n",
			},
			want: &contract.Usage{InputTokens: 2, OutputTokens: 3, TotalTokens: 5},
		},
	}
	t.Run("extracts responses output id", func(t *testing.T) {
		scanner := newUsageScanner(contract.ProtocolOpenAIResponses, false)
		recorder := httptest.NewRecorder()
		writer := scanner.wrap(recorder)
		if _, err := writer.Write([]byte(`{"id":"resp_out","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)); err != nil {
			t.Fatal(err)
		}
		_ = scanner.Usage()
		if scanner.OutputID() != "resp_out" {
			t.Fatalf("output id = %q", scanner.OutputID())
		}
	})

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scanner := newUsageScanner(test.protocol, test.streaming)
			recorder := httptest.NewRecorder()
			writer := scanner.wrap(recorder)
			for _, chunk := range test.chunks {
				if _, err := writer.Write([]byte(chunk)); err != nil {
					t.Fatal(err)
				}
			}
			got := scanner.Usage()
			if test.want == nil {
				if got != nil {
					t.Fatalf("usage = %#v, want nil", got)
				}
				return
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("usage = %#v, want %#v", got, test.want)
			}
			if recorder.Body.String() != strings.Join(test.chunks, "") {
				t.Fatalf("scanner altered response bytes")
			}
		})
	}
}

func TestUsageScannerResponsesTerminalEvents(t *testing.T) {
	for _, test := range []struct {
		event    string
		complete bool
	}{
		{"response.completed", true},
		{"response.incomplete", true},
		{"response.failed", false},
	} {
		t.Run(test.event, func(t *testing.T) {
			scanner := newUsageScanner(contract.ProtocolOpenAIResponses, true)
			writer := scanner.wrap(httptest.NewRecorder())
			if _, err := fmt.Fprintf(writer, "data: {\"type\":%q,\"response\":{\"usage\":{\"input_tokens\":5,\"output_tokens\":2,\"total_tokens\":7}}}\n", test.event); err != nil {
				t.Fatal(err)
			}
			usage := scanner.Usage()
			if usage == nil || usage.InputTokens != 5 || usage.OutputTokens != 2 || scanner.complete != test.complete {
				t.Fatalf("usage=%#v complete=%t, want 5/2 complete=%t", usage, scanner.complete, test.complete)
			}
		})
	}
}

func TestNormalizeAnthropicUsage(t *testing.T) {
	got := normalizeAnthropicUsage(intPtr(50), intPtr(7), intPtr(100), intPtr(20))
	want := &contract.Usage{
		InputTokens: 170, OutputTokens: 7, TotalTokens: 177,
		CacheReadTokens:  intPtr(100),
		CacheWriteTokens: intPtr(20),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalize = %#v, want %#v", got, want)
	}
	if got.CacheReadTokens == nil || *got.CacheReadTokens > got.InputTokens {
		t.Fatal("cache_read must be a subset of normalized input")
	}
}

func TestUsageScannerOverflowDisablesCapture(t *testing.T) {
	scanner := newUsageScanner(contract.ProtocolOpenAIResponses, false)
	writer := scanner.wrap(httptest.NewRecorder())
	writer.WriteHeader(http.StatusOK)
	huge := strings.Repeat("x", maxResponseInspectionBytes+1)
	_, _ = writer.Write([]byte(huge))
	if scanner.Usage() != nil {
		t.Fatal("overflow should disable usage")
	}
}

func TestUsageScannerGzipNonStreaming(t *testing.T) {
	const plain = `{"id":"r","usage":{"input_tokens":3,"output_tokens":5,"total_tokens":8}}`
	compressed := gzipBytes(t, []byte(plain))

	t.Run("parses usage from gzip body", func(t *testing.T) {
		scanner := newUsageScanner(contract.ProtocolOpenAIResponses, false)
		recorder := httptest.NewRecorder()
		writer := scanner.wrap(recorder)
		writer.Header().Set("Content-Encoding", "gzip")
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusOK)
		if _, err := writer.Write(compressed); err != nil {
			t.Fatal(err)
		}
		got := scanner.Usage()
		want := &contract.Usage{InputTokens: 3, OutputTokens: 5, TotalTokens: 8}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("usage = %#v, want %#v", got, want)
		}
		if !bytes.Equal(recorder.Body.Bytes(), compressed) {
			t.Fatal("scanner altered gzip response bytes")
		}
	})

	t.Run("over-cap decompressed payload yields null", func(t *testing.T) {
		// Highly compressible payload expands past the metadata cap.
		hugePlain := `{"pad":"` + strings.Repeat("a", maxResponseInspectionBytes+1) + `","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
		scanner := newUsageScanner(contract.ProtocolOpenAIResponses, false)
		writer := scanner.wrap(httptest.NewRecorder())
		writer.Header().Set("Content-Encoding", "gzip")
		writer.WriteHeader(http.StatusOK)
		if _, err := writer.Write(gzipBytes(t, []byte(hugePlain))); err != nil {
			t.Fatal(err)
		}
		if scanner.Usage() != nil {
			t.Fatal("over-cap decompressed body should yield null usage")
		}
	})

	t.Run("unknown encoding yields null", func(t *testing.T) {
		scanner := newUsageScanner(contract.ProtocolOpenAIResponses, false)
		writer := scanner.wrap(httptest.NewRecorder())
		writer.Header().Set("Content-Encoding", "br")
		writer.WriteHeader(http.StatusOK)
		if _, err := writer.Write([]byte(plain)); err != nil {
			t.Fatal(err)
		}
		if scanner.Usage() != nil {
			t.Fatal("unknown content-encoding should yield null usage")
		}
	})
}

func gzipBytes(t *testing.T, plain []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestBillingUsageKeepsCacheTTLAndStreamCompletion(t *testing.T) {
	scanner := newUsageScanner(contract.ProtocolAnthropicMessages, true)
	scanner.observe([]byte("data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10,\"output_tokens\":1,\"cache_read_input_tokens\":20,\"cache_creation_input_tokens\":30,\"cache_creation\":{\"ephemeral_1h_input_tokens\":8}}}}\n\n"))
	usage := scanner.Usage()
	if usage == nil || usage.InputTokens != 60 || usage.CacheWrite1hTokens == nil || *usage.CacheWrite1hTokens != 8 || scanner.complete {
		t.Fatalf("partial=%+v complete=%v", usage, scanner.complete)
	}
	scanner.observe([]byte("data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":12}}\n\n"))
	usage = scanner.Usage()
	if usage.OutputTokens != 12 || !scanner.complete {
		t.Fatalf("final=%+v complete=%v", usage, scanner.complete)
	}
}

func TestBillingUsageAudioAndGeminiThoughts(t *testing.T) {
	scanner := newUsageScanner(contract.ProtocolOpenAIChat, false)
	scanner.observe([]byte(`{"usage":{"prompt_tokens":100,"completion_tokens":50,"total_tokens":150,"prompt_tokens_details":{"audio_tokens":20},"completion_tokens_details":{"audio_tokens":10}}}`))
	usage := scanner.Usage()
	if usage == nil || usage.InputAudioTokens == nil || *usage.InputAudioTokens != 20 || usage.OutputAudioTokens == nil || *usage.OutputAudioTokens != 10 {
		t.Fatalf("audio=%+v", usage)
	}
	scanner = newUsageScanner(contract.ProtocolGoogleGenerateContent, true)
	scanner.observe([]byte("data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":100,\"candidatesTokenCount\":30,\"thoughtsTokenCount\":20,\"totalTokenCount\":150}}\n\n"))
	usage = scanner.Usage()
	if usage == nil || usage.OutputTokens != 50 || usage.TotalTokens != 150 || !scanner.complete {
		t.Fatalf("thoughts=%+v", usage)
	}
}

func TestGeminiAudioModalityBreakdown(t *testing.T) {
	tests := []struct {
		name, input, output   string
		wantInput, wantOutput *int
	}{
		{"missing", `null`, `null`, nil, nil},
		{"empty", `[]`, `[]`, nil, nil},
		{"text only", `[{"modality":"TEXT","tokenCount":100}]`, `[{"modality":"TEXT","tokenCount":30}]`, intPtr(0), intPtr(0)},
		{"mixed audio", `[{"modality":"TEXT","tokenCount":70},{"modality":"AUDIO","tokenCount":30}]`, `[{"modality":"TEXT","tokenCount":10},{"modality":"AUDIO","tokenCount":20}]`, intPtr(30), intPtr(20)},
		{"images and video", `[{"modality":"TEXT","tokenCount":30},{"modality":"IMAGE","tokenCount":20},{"modality":"VIDEO","tokenCount":50}]`, `[{"modality":"IMAGE","tokenCount":30}]`, intPtr(0), intPtr(0)},
		{"partial", `[{"modality":"TEXT","tokenCount":80}]`, `[{"modality":"AUDIO","tokenCount":10}]`, nil, nil},
		{"invalid counts", `[{"modality":"AUDIO","tokenCount":-1}]`, `[{"modality":"AUDIO","tokenCount":31}]`, nil, nil},
		{"unknown modality", `[{"modality":"OTHER","tokenCount":100}]`, `[{"modality":"AUDIO"}]`, nil, nil},
		{"malformed details", `{"modality":"AUDIO"}`, `"bad"`, nil, nil},
	}
	for _, tt := range tests {
		for _, streaming := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", tt.name, streaming), func(t *testing.T) {
				scanner := newUsageScanner(contract.ProtocolGoogleGenerateContent, streaming)
				body := fmt.Sprintf(`{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":30,"thoughtsTokenCount":20,"totalTokenCount":150,"promptTokensDetails":%s,"candidatesTokensDetails":%s}}`, tt.input, tt.output)
				if streaming {
					body = "data: " + body + "\n\n"
				}
				scanner.observe([]byte(body))
				usage := scanner.Usage()
				if usage == nil || usage.OutputTokens != 50 || !reflect.DeepEqual(usage.InputAudioTokens, tt.wantInput) || !reflect.DeepEqual(usage.OutputAudioTokens, tt.wantOutput) {
					t.Fatalf("usage=%+v", usage)
				}
			})
		}
	}
}

func TestGeminiTotalsCanBePricedWithoutAudioDetails(t *testing.T) {
	scanner := newUsageScanner(contract.ProtocolGoogleGenerateContent, true)
	scanner.observe([]byte("data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":1000000,\"candidatesTokenCount\":60000,\"thoughtsTokenCount\":40000,\"cachedContentTokenCount\":400000,\"totalTokenCount\":1100000}}\n\n"))
	usage := scanner.Usage()
	if usage == nil || usage.InputAudioTokens != nil || !scanner.complete {
		t.Fatalf("usage=%+v complete=%v", usage, scanner.complete)
	}
	value, err := pricing.Evaluate(`tier("standard", p * 0.75 + cr * 0.075 + ai * 0.75 + c * 3.75)`, usage, time.Now())
	if err != nil || value.AmountUSD != "0.855000000" {
		t.Fatalf("value=%+v error=%v", value, err)
	}
}
