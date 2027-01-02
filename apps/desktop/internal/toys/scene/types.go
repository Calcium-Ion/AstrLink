// Package scene defines the desktop pet simulation's inputs and render snapshots.
// Published values, including referenced data and slice backing arrays, are
// immutable. Coordinates are overlay-local points from the top left unless noted.
package scene

import (
	"encoding/json"
	"image"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// Engine runs serially on the host graph. Apply preserves event order even
// between ticks. Step returns the pending actions once, including on a zero
// duration step after input. The host processes actions even on a render skip.
type Engine interface {
	Apply(Input)
	Step(dt time.Duration, now time.Time) (Frame, []Action)
}

// Input is a partial update. Nil fields leave state unchanged. Generation
// identifies the surface, At is the sample time (before posting to the graph).
// Apply a carry with its destination geometry before the next pointer sample.
// Only replaceable samples may be coalesced, never edges, gestures or carries.
type Input struct {
	Generation uint64
	At         time.Time
	Prefs      *Prefs
	Reading    *Reading
	Idle       *Idle
	Pointer    *Pointer
	Geometry   *Geometry
	Carry      *Carry
	Gesture    *Gesture
	Layout     *Layout
	Memo       *Memo // restored or merged state, supplied before ordinary updates
	Resume     bool  // cancel only the timed hide
}

// Prefs includes the current memo quiet setting even on locale-only updates.
type Prefs struct {
	prefs.DesktopToysPreferences
	Locale prefs.Locale
	Quiet  bool
}

// PreparedActivity is an immutable, pre-parsed Core activity snapshot built
// off the UI graph so large or deep session trees never stall rendering.
type PreparedActivity struct {
	valid    bool
	activity activity
}

// Reading carries the original Core request activity response (or an
// off-graph Prepared snapshot). Today is the last successful local-day
// snapshot, nil before usage is known.
type Reading struct {
	Activity json.RawMessage
	Prepared *PreparedActivity
	Today    *Today
	Sample   bool
}

type Today struct {
	Tokens int64
	Hours  []int64 // empty or 24 local buckets starting at midnight
	Model  *string
	Client *string
}

type Idle struct {
	IdleDuration time.Duration
	Available    bool
	AwayAfter    time.Duration // host threshold accounting for AI activity and debug overrides
}

type Point struct{ X, Y float64 }
type Rect struct{ X, Y, W, H float64 }

type Geometry struct {
	Bounds     Rect    // global screen units, including negative origins
	W, H       float64 // actual overlay size in points
	Top, Floor float64
	Dock       *Dock
	Scale      float64 // global units per point
	DPR        float64 // device pixels per point
	Fullscreen bool    // a full-screen window on this display
}

type Dock struct{ X0, X1, Y float64 }

type Carry struct{ DX, DY float64 }

type PointerSource uint8

const (
	PointerGlobal PointerSource = iota // passive probe, never starts a grab
	PointerLocal                       // panel event
)

type ButtonEdge uint8

const (
	EdgeNone ButtonEdge = iota
	EdgeDown
	EdgeUp
)

// Pointer is a primary-button sample. Input.Generation and Input.At tag it
// for stale-sample rejection. Lost cancels capture, Outside alone does not.
type Pointer struct {
	Source        PointerSource
	Global        Point // global screen units for probe samples
	Local         Point // also valid outside the panel during capture
	Down          bool
	Edge          ButtonEdge
	Outside, Lost bool
}

type GestureKind string

const (
	GestureDown        GestureKind = "down"
	GestureMove        GestureKind = "move"
	GestureUp          GestureKind = "up"
	GestureCancel      GestureKind = "cancel"
	GestureDoubleClick GestureKind = "doubleClick"
	GestureContextMenu GestureKind = "contextMenu"
	GestureMenuSelect  GestureKind = "menuSelect"
	GestureBuyTea      GestureKind = "buyTea"
	GestureInspectTea  GestureKind = "inspectTea"
	GestureServeTea    GestureKind = "serveTea"
	GestureMenuDismiss GestureKind = "menuDismiss"
	GestureBubbleClick GestureKind = "bubbleClick"
	GestureHover       GestureKind = "hover"
)

// Gesture is dispatched by the view. Down, move and up are primary only.
type Gesture struct {
	Kind     GestureKind
	Position Point
	Item     MenuID   // menu selection
	Offer    TeaOffer // displayed shelf for a purchase or feeding
	Hovered  bool     // bubble enter/leave, including passive speech
}

// Layout reports native content measurements for the indicated render.
// The engine uses the dimensions to clamp and flip content and publish
// matching hit regions. A zero rect denotes absent content.
type Layout struct {
	RenderKey    uint64
	Bubble, Menu Rect
}

type PointerMode uint8

const (
	PointerNone PointerMode = iota
	PointerPainted
	PointerAuto
)

// Frame is a fully resolved scene. RenderKey changes with visible or
// interactive state (including geometry, scale, locale and gear).
type Frame struct {
	Geometry    Geometry
	Locale      prefs.Locale
	Pose        Pose
	Effects     []Effect
	Orbs        []Orb
	Chips       []Chip // top first
	Speech      Speech
	Menu        Menu          `json:",omitzero"`
	Visibility  PetVisibility `json:",omitzero"`
	HitRects    HitRects
	PointerMode PointerMode
	HoldActive  bool          // from primary press through release or cancellation
	CarryActive bool          // only after the drag threshold
	NextDelay   time.Duration // 30 Hz busy, 15 Hz normal, 6 Hz sleeping
	RenderKey   uint64
}

// Pose uses the JSON kit's clip, frame and face keys. An empty frame or
// face keeps the base art. Facing positions decorations, never mirrors art.
type Pose struct {
	Pixels            *image.RGBA        `json:"-"` // Immutable frame shared by painting and input.
	KitID             prefs.PetCharacter // concrete client, never auto
	Clip, Frame, Face string
	Detail            string // Ears, hair or tail moving independently during work.
	LegLift           int    // -1 neither, 0 near, 1 far
	CurlSway          int    // -1, 0, +1 columns
	GearStage         int    // fitted headpiece, 0 for none
	Drink             MenuID // only while serving a chosen drink
	Mug               bool   // earned by this pet, also used during work breaks
	Facing            int    // -1 left, +1 right

	CellSize float64 // logical points per kit pixel for drawing and hit testing
	Anchor   Point   // drawn foot line after bob and hop
	Hand     Point
	Body     Rect // drawn crown to soles, before hit padding
	Blush    float64

	Hovered, GrabEnabled   bool
	Held, Flying, Sleeping bool
}

type EffectKind string

const (
	EffectParticle  EffectKind = "particle"
	EffectHeart     EffectKind = "heart"
	EffectSpark     EffectKind = "spark"
	EffectBurst     EffectKind = "burst"
	EffectConfetti  EffectKind = "confetti"
	EffectSweat     EffectKind = "sweat"
	EffectDizzyStar EffectKind = "dizzyStar"
	EffectDust      EffectKind = "dust"
	EffectThought   EffectKind = "thought"
	EffectZ         EffectKind = "z"
	EffectBang      EffectKind = "bang"
	EffectAnger     EffectKind = "anger"
)

// Effect is a single resolved mark. The engine advances motion and opacity.
// Particle positions are top-left, other marks are centred on Position.
type Effect struct {
	Kind        EffectKind
	Position    Point
	Size, Alpha float64
	Ink         string // palette name or hex color
	Client      string // client tint when Ink is empty
	OrbLayer    bool   // drawn after orbs instead of after the pet
	LitDots     int    // 0..3 for a thought cloud
}

type Orb struct {
	ID, Client, Model string
	Vendor            string  // optional mark override, otherwise resolve from Model
	Position          Point   // centre
	Scale, Alpha      float64 // final alpha includes model fade and waiting dim
	RingProgress      float64 // 0 off, 1 full working ring
	Held              bool
	Card              *HoverCard // nil until hover delay elapses
}

type HoverCard struct {
	Anchor              Point
	Name, Action, Model string
}

type Chip struct {
	Anchor Point
	Text   string // tool with optional repetition count or rounded tok/s
	Client string // tint
}

type SpeechKind string

const (
	SpeechReply     SpeechKind = "reply"
	SpeechFailover  SpeechKind = "failover"
	SpeechMilestone SpeechKind = "milestone"
	SpeechBack      SpeechKind = "back"
	SpeechGreet     SpeechKind = "greet"
	SpeechPoked     SpeechKind = "poked"
	SpeechCompanion SpeechKind = "companion"
)

type Speech struct {
	Visible             bool
	Kind                SpeechKind
	Icon                EffectKind
	Title, Text, Action string // localized, Action labels the records link
	Clickable           bool
	Greeting            *Greeting
	Anchor              Point // bottom centre above the pet, top centre below
	FlipBelow           bool
	Bounds              Rect // includes passive bubbles for hover
}

type Greeting struct {
	Replies, Pats  int
	Today          *Today
	Milestones     []Milestone
	Lines          []string // localized milestone, next gap, peak and busiest model/client
	Hour, PeakHour int      // local 0..23, peak -1 without usage
	ChartLabel     string
}

type MenuID string

const (
	MenuPat      MenuID = "pat"
	MenuGreet    MenuID = "greet"
	MenuQuiet    MenuID = "quiet"
	MenuHide     MenuID = "hide"
	MenuOpen     MenuID = "open"
	MenuSettings MenuID = "settings"
)

type Menu struct {
	Open      bool
	Anchor    Point
	Items     []MenuItem
	Companion CompanionMenu
}

type MenuItem struct {
	ID                MenuID
	Label             string
	Checked, Disabled bool
	SeparatorBefore   bool
}

// A zero rect takes no input. Body is a stable layout reference at the
// resting foot line. Only the moving pose's opaque cells receive input.
type HitRects struct {
	Body   Rect
	Bubble Rect // actionable speech only
	Menu   Rect // open menu only
}

type Milestone struct {
	Tokens int64 `json:"tokens"`
	At     int   `json:"at"` // minutes after local midnight
}

// Memo keeps the normalized spot, concrete character and quiet preference
// across local-day resets. Milestones are oldest first.
// LastMilestone and LastMilestoneAt mirror the last entry, or zero if empty.
type Memo struct {
	Companionship    Companionship      `json:"companionship,omitzero"`
	HasSpot          bool               `json:"hasSpot"`
	SpotX            float64            `json:"spotX"`
	SpotY            float64            `json:"spotY"`
	Character        prefs.PetCharacter `json:"character"`
	CharacterTouched bool               `json:"characterTouched,omitempty"`
	Quiet            bool               `json:"quiet"`
	QuietTouched     bool               `json:"quietTouched,omitempty"`
	HiddenUntil      int64              `json:"hiddenUntil,omitempty"` // Unix milliseconds, independent of the local day
	Date             string             `json:"date"`
	Replies          int                `json:"replies"`
	Pats             int                `json:"pats"`
	Milestones       []Milestone        `json:"milestones,omitempty"`
	LastMilestone    int64              `json:"lastMilestone"`   // tokens
	LastMilestoneAt  int                `json:"lastMilestoneAt"` // local minutes
	Imported         bool               `json:"imported"`        // one-time legacy memo migration
}

type ActionKind string

const (
	ActionOpenMain       ActionKind = "openMain"
	ActionOpenRecords    ActionKind = "openRecords"
	ActionOpenSettings   ActionKind = "openSettings"
	ActionSetQuiet       ActionKind = "setQuiet"
	ActionSaveMemo       ActionKind = "saveMemo"
	ActionSetPointerMode ActionKind = "setPointerMode"
)

// Action carries only the payload named by Kind. Navigation has no payload.
type Action struct {
	Kind        ActionKind
	Quiet       bool
	Memo        *Memo
	PointerMode PointerMode
}
