package scene

import (
	"math"
	"strconv"
)

type sampleStep struct {
	act, tool      string
	rate, duration float64
}
type sampleConversation struct {
	id, client   string
	models       []string
	script       []sampleStep
	index, model int
	left         float64
}
type sample struct {
	elapsed       float64
	ticks         int
	conversations []sampleConversation
}

func newSample() *sample {
	return &sample{conversations: []sampleConversation{
		{id: "sample-cc", client: "claude_code", models: []string{"claude-opus-5-5"}, script: []sampleStep{
			{"bash", "Bash", 0, 7},
			{"think", "", 0, 5},
			{"write", "", 110, 7},
			{"read", "Read", 0, 5},
			{"edit", "Edit", 0, 6},
			{"think", "", 0, 4},
			{"search", "WebSearch", 0, 6},
			{"write", "", 150, 6},
			{"wait", "", 0, 10}}},
		{id: "sample-codex", client: "codex", models: []string{"gpt-5.5"}, script: []sampleStep{
			{"think", "", 0, 6},
			{"edit", "Edit", 0, 7},
			{"bash", "Bash", 0, .8},
			{"think", "", 0, 4},
			{"write", "", 95, 8},
			{"wait", "", 0, 10}}},
		{id: "sample-ds", client: "deepseek_harness", models: []string{"kimi-k3", "deepseek-v4"}, script: []sampleStep{
			{"read", "Read", 0, 6},
			{"think", "", 0, 5},
			{"write", "", 86, 8},
			{"search", "WebSearch", 0, 1.2},
			{"bash", "Bash", 0, 5},
			{"write", "", 125, 6},
			{"wait", "", 0, 9}}},
	}}
}

func (e *PetEngine) playSample(dt float64) {
	s := e.sample
	s.elapsed += dt
	if s.elapsed < .25-1e-9 {
		return
	}
	s.elapsed -= .25
	s.ticks++
	for i := range s.conversations {
		c := &s.conversations[i]
		if s.ticks == 1 {
			c.left = c.script[0].duration
		}
		c.left -= .25
		for c.left <= 0 {
			c.index++
			if c.index == len(c.script) {
				c.index = 0
				c.model = (c.model + 1) % len(c.models)
			}
			c.left += c.script[c.index].duration
		}
	}
	if s.ticks%4 != 0 {
		return
	}
	seconds := s.ticks / 4
	var a activity
	for _, c := range s.conversations {
		v := c.script[c.index]
		rate := v.rate * (.85 + .25*math.Sin(float64(seconds)*1.7+float64(len(c.id))))
		m := conversation{lane: lane{id: c.id, act: v.act, tool: v.tool}, client: c.client, rate: rate, model: c.models[c.model]}
		if c.id == "sample-ds" {
			n := seconds / 45
			for j := max(0, n-4); j < n; j++ {
				m.failovers = append(m.failovers, c.id+"-f"+strconv.Itoa(j))
			}
		}
		a.members = append(a.members, m)
		a.rate += rate
	}
	e.syncCrew(a)
	k := float64(seconds%80) / 80
	var tokens int64
	if k > 0 {
		tokens = int64(round(3e4 * math.Pow(2e9/3e4, k)))
	}
	e.usage(&Today{Tokens: tokens})
}
