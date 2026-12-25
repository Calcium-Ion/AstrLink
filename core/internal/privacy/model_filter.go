package privacy

import (
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/core/contract"
)

// Local NER models emit raw character spans without the structural validators
// that ModeRegex applies, so code content (pnpm package specifiers, MCP tool
// names, dummy test fixtures, short lowercase identifiers, and single-rune
// mid-word fragments) can produce high-confidence false positives.
//
// filterLocalModelFindings discards syntactically invalid local-model spans
// before partitionFindings — matching how regex.go validators and
// alignStructuredFindings discard invalid candidates — while preserving real
// secrets, valid emails, ordinary usernames, and AstrLink's own placeholders
// and identifiers.

// canonicalMCPToolNamePattern matches strictly lowercase, double-underscore
// delimited MCP tool names such as mcp__nowledge_mem__memory_add. Mixed case
// and secret prefixes never match.
var canonicalMCPToolNamePattern = regexp.MustCompile(`^mcp__[a-z0-9]+(?:[_-][a-z0-9]+)*__[a-z0-9]+(?:[_-][a-z0-9]+)*$`)

var (
	astrLinkLocalTokenPattern = regexp.MustCompile(`^astr_[A-Za-z0-9_-]{43}$`)
	jwtSecretPattern          = regexp.MustCompile(`^eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}$`)
	knownVendorSecretPattern  = regexp.MustCompile(`^(?:sk-(?:proj-|ant-)?[A-Za-z0-9_-]{20,}|sk_(?:live|test)_[A-Za-z0-9_-]{20,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{35}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|astr_[A-Za-z0-9_-]{43})$`)
	uuidPattern               = regexp.MustCompile(`(?:^|[^0-9A-Fa-f])([0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12})(?:$|[^0-9A-Fa-f])`)
)

const (
	maxDeclaredToolNameBytes  = 256
	maxShortLowercaseSecret   = 6
	maxPlainSnakeSecretBytes  = 32
	minPlainSnakeSegments     = 2
	maxPlainSnakeSegments     = 3
	minPlainSnakeSegmentBytes = 2
	maxPlainSnakeSegmentBytes = 20
	maxAssignmentKeyBytes     = 64
	minCredentialTokenLen     = 16
	minDigitFreeMixedCredLen  = 20
	minCredentialEntropy      = 3.2
	minDigitFreeMixedEntropy  = 3.6
	minUUIDHexEntropy         = 3.0
)

type secretStopwordCatalog struct {
	single map[string]struct{}
	multi  [][]string
}

var secretStopwords = sync.OnceValue(func() secretStopwordCatalog {
	catalog := secretStopwordCatalog{
		single: make(map[string]struct{}, len(genericSecretStopwords)),
	}
	seenMulti := make(map[string]struct{})
	for _, raw := range genericSecretStopwords {
		parts := splitAlphaNumTokens(strings.ToLower(raw))
		switch len(parts) {
		case 0:
			continue
		case 1:
			catalog.single[parts[0]] = struct{}{}
		default:
			key := strings.Join(parts, " ")
			if _, exists := seenMulti[key]; !exists {
				seenMulti[key] = struct{}{}
				catalog.multi = append(catalog.multi, parts)
			}
		}
	}
	return catalog
})

func filterLocalModelFindings(
	findings []Finding,
	segments []Segment,
	declaredTools map[string]struct{},
) []Finding {
	if len(findings) == 0 {
		return findings
	}
	filtered := make([]Finding, 0, len(findings))
	for _, finding := range findings {
		if keepLocalModelFinding(finding, segments, declaredTools) {
			filtered = append(filtered, finding)
		}
	}
	return filtered
}

func keepLocalModelFinding(
	finding Finding,
	segments []Segment,
	declaredTools map[string]struct{},
) bool {
	if finding.Segment < 0 || finding.Segment >= len(segments) {
		return true
	}
	text := segments[finding.Segment].Value
	if finding.Start < 0 || finding.End > len(text) || finding.Start >= finding.End {
		return false
	}
	value := text[finding.Start:finding.End]
	// Keep AstrLink's own placeholders and identifiers so partitionFindings
	// still records their specific suppression reasons.
	if isNaturalPlaceholder(finding.Kind, value) ||
		isTokenPlaceholderSpan(text, finding.Start, finding.End) ||
		isAstrLinkIdentifierSpan(text, finding.Start, finding.End) {
		return true
	}
	switch finding.Kind {
	case KindEmail:
		return validLocalModelEmail(text, finding.Start, finding.End)
	case KindAccount:
		return validLocalModelAccount(text, finding.Start, finding.End, declaredTools)
	case KindCommonSecret:
		return validLocalModelSecret(segments[finding.Segment], finding.Start, finding.End, declaredTools)
	default:
		return true
	}
}

func validLocalModelEmail(text string, start, end int) bool {
	start, end = trimEmailSpan(text, start, end)
	if start >= end {
		return false
	}
	val := text[start:end]
	if len(val) > len("mailto:") && strings.EqualFold(val[:len("mailto:")], "mailto:") {
		start += len("mailto:")
		val = text[start:end]
	}
	if !validEmailSyntax(val) {
		return false
	}
	at := strings.IndexByte(val, '@')
	if isPrecededByScopedPackage(text, start, val[:at], val[at+1:]) {
		return false
	}
	// Mirror regex.go's trailing word boundary and validEmailBoundary so a
	// partial prefix inside a longer domain label or version suffix is rejected.
	if end < len(text) && (isASCIIAlphaNum(text[end]) || text[end] == '_') {
		return false
	}
	return validEmailBoundary(text, start, end)
}

// trimEmailSpan peels alternating outer wrappers (ASCII quotes/brackets/parens
// and common full-width wrappers) and trailing ASCII or CJK punctuation until
// stable, handling spans such as `"alice@company.org",` or `alice@company.org。`.
func trimEmailSpan(text string, start, end int) (int, int) {
	for start < end {
		prevStart, prevEnd := start, end
		start, end = trimSpanWrappers(text, start, end, true)
		start, end = trimFullWidthWrappers(text, start, end)
		if start != prevStart || end != prevEnd {
			continue
		}
		r, size := utf8.DecodeLastRuneInString(text[start:end])
		if size > 0 && isEmailTrailingPunctuationRune(r) {
			end -= size
			start, end = trimASCIIWhitespaceSpan(text, start, end)
			continue
		}
		break
	}
	return start, end
}

func trimFullWidthWrappers(text string, start, end int) (int, int) {
	for start < end {
		open, openSize := utf8.DecodeRuneInString(text[start:end])
		close, closeSize := utf8.DecodeLastRuneInString(text[start:end])
		if openSize+closeSize > end-start {
			break
		}
		matched := (open == '（' && close == '）') ||
			(open == '《' && close == '》') ||
			(open == '「' && close == '」') ||
			(open == '『' && close == '』') ||
			(open == '【' && close == '】') ||
			(open == '“' && close == '”') ||
			(open == '‘' && close == '’')
		if !matched {
			break
		}
		if strings.ContainsRune(text[start+openSize:end-closeSize], close) {
			break
		}
		start, end = trimASCIIWhitespaceSpan(text, start+openSize, end-closeSize)
	}
	return start, end
}

func validEmailSyntax(value string) bool {
	at := strings.IndexByte(value, '@')
	if at <= 0 || at == len(value)-1 {
		return false
	}
	local := value[:at]
	domain := value[at+1:]
	if strings.IndexByte(domain, '@') >= 0 {
		return false
	}
	return validEmailLocalPart(local) && validEmailDomain(domain)
}

func validEmailLocalPart(local string) bool {
	if len(local) == 0 || local[0] == '.' || local[len(local)-1] == '.' {
		return false
	}
	prevDot := false
	for index := 0; index < len(local); index++ {
		ch := local[index]
		if ch == '.' {
			if prevDot {
				return false
			}
			prevDot = true
			continue
		}
		prevDot = false
		if !isEmailLocalByte(ch) {
			return false
		}
	}
	return true
}

func isEmailLocalByte(ch byte) bool {
	if isASCIIAlphaNum(ch) {
		return true
	}
	switch ch {
	case '.', '!', '#', '$', '%', '&', '\'', '*', '+', '/', '=', '?', '^', '_', '`', '{', '|', '}', '~', '-':
		return true
	default:
		return false
	}
}

func validEmailDomain(domain string) bool {
	if len(domain) == 0 || len(domain) > 253 {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if !validDNSLabel(label) {
			return false
		}
	}
	return validEmailTLD(labels[len(labels)-1])
}

func validDNSLabel(label string) bool {
	if len(label) == 0 || len(label) > 63 {
		return false
	}
	if !isASCIIAlphaNum(label[0]) || !isASCIIAlphaNum(label[len(label)-1]) {
		return false
	}
	for index := 1; index < len(label)-1; index++ {
		ch := label[index]
		if !isASCIIAlphaNum(ch) && ch != '-' {
			return false
		}
	}
	return true
}

func validEmailTLD(tld string) bool {
	if len(tld) < 2 || len(tld) > 63 {
		return false
	}
	if len(tld) >= 5 && strings.EqualFold(tld[:4], "xn--") {
		return isASCIIAlphaNum(tld[4])
	}
	for index := 0; index < len(tld); index++ {
		if !isASCIIAlpha(tld[index]) {
			return false
		}
	}
	return true
}

// isPrecededByScopedPackage reports whether a span starting at start sits
// inside a scoped npm/pnpm specifier such as @scope/pkg@1.9.beta or
// @scope+pkg@1.9.beta. Real domains (such as cc @team/alice@company.org or
// ping @ops+alice@company.org) are kept; pure numeric TLDs like @1.9.1 are
// already rejected by validEmailTLD.
func isPrecededByScopedPackage(text string, start int, local, domain string) bool {
	if start == 0 || !isVersionLikeDomain(domain) {
		return false
	}
	if text[start-1] == '@' {
		if strings.ContainsAny(local, "+/") && (start == 1 || !isASCIIAlphaNum(text[start-2])) {
			return true
		}
		return false
	}
	if text[start-1] != '+' && text[start-1] != '/' {
		return false
	}
	pos := start - 2
	if pos < 0 || !isPackageScopeByte(text[pos]) {
		return false
	}
	for pos >= 0 && isPackageScopeByte(text[pos]) {
		pos--
	}
	return pos >= 0 && text[pos] == '@' && (pos == 0 || !isASCIIAlphaNum(text[pos-1]))
}

// isVersionLikeDomain reports whether domain looks like a package version
// suffix (e.g. 1.9.beta, v1.9.beta, 2.0-rc.alpha) rather than a real email
// domain (including numeric SLDs such as 163.com).
func isVersionLikeDomain(domain string) bool {
	if domain == "" {
		return false
	}
	trimmed := domain
	if (trimmed[0] == 'v' || trimmed[0] == 'V') && len(trimmed) > 1 && isASCIIDigit(trimmed[1]) {
		trimmed = trimmed[1:]
	}
	if !isASCIIDigit(trimmed[0]) {
		return false
	}
	labels := strings.Split(trimmed, ".")
	if len(labels) >= 3 && len(labels[1]) > 0 && isASCIIDigit(labels[1][0]) {
		return true
	}
	return strings.Contains(labels[0], "-")
}

func isPackageScopeByte(ch byte) bool {
	return isASCIIAlphaNum(ch) || ch == '-' || ch == '_' || ch == '.'
}

func isEmailTrailingPunctuationRune(r rune) bool {
	switch r {
	case '.', ',', ';', ':', '!', '?', ')', ']', '}', '>',
		'。', '，', '；', '：', '！', '？', '、', '）', '］', '｝', '》', '」', '』', '】':
		return true
	default:
		return false
	}
}

func validLocalModelAccount(
	text string,
	start, end int,
	declaredTools map[string]struct{},
) bool {
	tStart, tEnd := trimSpanWrappers(text, start, end, false)
	if tStart >= tEnd {
		return false
	}
	inner := text[tStart:tEnd]
	if utf8.RuneCountInString(inner) <= 1 {
		return false
	}
	if splitsASCIIWord(text, tStart, tEnd) {
		return false
	}
	if isToolNameCandidate(inner, declaredTools) || isAgentMessageIdentifier(text, tStart, tEnd) {
		return false
	}
	return true
}

// isAgentMessageIdentifier rejects the short lowercase names emitted by agent
// orchestration logs, such as "Agent docmerge sent a message:". These are
// workflow identifiers rather than account values; the surrounding phrase is
// specific enough not to affect ordinary usernames in prose.
func isAgentMessageIdentifier(text string, start, end int) bool {
	const prefix = "Agent "
	const suffix = " sent a message:"
	return start >= len(prefix) &&
		strings.EqualFold(text[start-len(prefix):start], prefix) &&
		strings.HasPrefix(text[end:], suffix)
}

func validLocalModelSecret(
	segment Segment,
	start, end int,
	declaredTools map[string]struct{},
) bool {
	text := segment.Value
	tStart, tEnd := trimSpanWrappers(text, start, end, false)
	if tStart >= tEnd {
		return false
	}
	inner := text[tStart:tEnd]
	if utf8.RuneCountInString(inner) <= 1 {
		return false
	}
	if isToolNameCandidate(inner, declaredTools) {
		return false
	}
	// Keep subword-truncated vendor secrets and high-entropy credentials
	// intact even if the model dropped one leading or trailing character.
	if splitsASCIIWord(text, tStart, tEnd) &&
		!isKnownVendorSecretShape(inner) &&
		!hasHighEntropyCredential(inner) {
		return false
	}
	if isShortLowercaseASCIIWord(inner) {
		return false
	}
	if isPlaceholderSecret(inner) {
		return false
	}
	if isPlainLowercaseSnakeIdentifier(inner) &&
		!hasSecretAssignmentContext(text, tStart) &&
		!hasSecretFieldPath(segment.Path) {
		return false
	}
	return true
}

// isPlainLowercaseSnakeIdentifier reports whether value is an ordinary 2- or
// 3-segment lowercase snake_case code identifier (such as danmaku_ddl,
// user_profile, or order_items_ddl) with no digits, uppercase letters, or
// punctuation.
func isPlainLowercaseSnakeIdentifier(value string) bool {
	if len(value) == 0 || len(value) > maxPlainSnakeSecretBytes {
		return false
	}
	segments := 0
	segLen := 0
	for index := 0; index < len(value); index++ {
		ch := value[index]
		if ch == '_' {
			if segLen < minPlainSnakeSegmentBytes || segLen > maxPlainSnakeSegmentBytes {
				return false
			}
			segments++
			segLen = 0
			continue
		}
		if ch < 'a' || ch > 'z' {
			return false
		}
		segLen++
	}
	if segLen < minPlainSnakeSegmentBytes || segLen > maxPlainSnakeSegmentBytes {
		return false
	}
	segments++
	return segments >= minPlainSnakeSegments && segments <= maxPlainSnakeSegments
}

// hasSecretAssignmentContext reports whether text immediately before start
// assigns to a secret-like key (e.g. password=..., secret: "...", DB_PASS=...,
// Authorization: Bearer ..., or 密码：...).
func hasSecretAssignmentContext(text string, start int) bool {
	pos := start
	sawSpace := false
	for pos > 0 {
		ch := text[pos-1]
		if ch == ' ' || ch == '\t' {
			sawSpace = true
			pos--
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			pos--
			if pos > 0 && text[pos-1] == '\\' {
				pos--
			}
			continue
		}
		break
	}
	if pos == 0 {
		return false
	}
	if sawSpace {
		if next, ok := trimPrecedingAuthScheme(text, pos); ok {
			pos = next
			for pos > 0 {
				ch := text[pos-1]
				if ch == ' ' || ch == '\t' {
					pos--
					continue
				}
				if ch == '"' || ch == '\'' || ch == '`' {
					pos--
					if pos > 0 && text[pos-1] == '\\' {
						pos--
					}
					continue
				}
				break
			}
			if pos == 0 {
				return false
			}
		}
	}
	r, size := utf8.DecodeLastRuneInString(text[:pos])
	switch r {
	case '=', ':':
		pos -= size
		if pos > 0 && (text[pos-1] == ':' || text[pos-1] == '=') {
			pos--
		}
	case '：':
		pos -= size
	default:
		return false
	}
	for pos > 0 {
		ch := text[pos-1]
		if ch == ' ' || ch == '\t' {
			pos--
			continue
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			pos--
			if pos > 0 && text[pos-1] == '\\' {
				pos--
			}
			continue
		}
		break
	}
	if pos == 0 {
		return false
	}
	if hasSecretCJKPrefix(text[:pos]) {
		return true
	}
	keyEnd := pos
	for pos > 0 && keyEnd-pos < maxAssignmentKeyBytes {
		ch := text[pos-1]
		if isASCIIAlphaNum(ch) || ch == '_' || ch == '-' || ch == '.' {
			pos--
			continue
		}
		break
	}
	if pos == keyEnd {
		return false
	}
	return keyLooksSecret(text[pos:keyEnd])
}

func trimPrecedingAuthScheme(text string, end int) (int, bool) {
	for _, scheme := range []string{"bearer", "basic", "token"} {
		if end >= len(scheme) && strings.EqualFold(text[end-len(scheme):end], scheme) {
			before := end - len(scheme)
			if before == 0 || !isASCIIAlphaNum(text[before-1]) {
				return before, true
			}
		}
	}
	return end, false
}

func hasSecretCJKPrefix(prefix string) bool {
	for _, label := range []string{"密码", "口令", "密钥", "秘钥", "令牌", "凭证"} {
		if strings.HasSuffix(prefix, label) {
			return true
		}
	}
	return false
}

func hasSecretFieldPath(path string) bool {
	// Walk past trailing numeric array indices (e.g. /.../secrets/0 -> secrets).
	end := len(path)
	for end > 0 {
		slash := strings.LastIndexByte(path[:end], '/')
		if slash < 0 {
			return false
		}
		segment := path[slash+1 : end]
		if segment == "" {
			return false
		}
		if isAllASCIIDigits(segment) {
			end = slash
			continue
		}
		key := strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
		return keyLooksSecret(key)
	}
	return false
}

func isAllASCIIDigits(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		if !isASCIIDigit(value[index]) {
			return false
		}
	}
	return true
}

func keyLooksSecret(key string) bool {
	for _, token := range splitAlphaNumTokens(key) {
		if isSecretKeyToken(token) {
			return true
		}
		for _, chunk := range splitReadableCamelToken(token) {
			if isSecretKeyToken(chunk) {
				return true
			}
		}
	}
	return false
}

func isSecretKeyToken(token string) bool {
	lower := strings.ToLower(token)
	if isSecretKeyWord(lower) {
		return true
	}
	trimmed := strings.TrimRight(lower, "0123456789")
	return trimmed != lower && trimmed != "" && isSecretKeyWord(trimmed)
}

func isSecretKeyWord(word string) bool {
	switch word {
	case "password", "passwords", "passwd", "pwd", "pass",
		"secret", "secrets", "token", "tokens", "key", "keys", "apikey", "apikeys",
		"passphrase", "passphrases", "credential", "credentials", "cred", "creds",
		"auth", "authorization", "pin", "private":
		return true
	default:
		return false
	}
}

func trimSpanWrappers(text string, start, end int, allowAngle bool) (int, int) {
	start, end = trimASCIIWhitespaceSpan(text, start, end)
	for end-start >= 2 {
		open, close := text[start], text[end-1]
		matched := (open == '"' && close == '"') ||
			(open == '\'' && close == '\'') ||
			(open == '`' && close == '`') ||
			(allowAngle && ((open == '<' && close == '>') || (open == '(' && close == ')')))
		if !matched {
			break
		}
		if strings.IndexByte(text[start+1:end-1], close) >= 0 {
			break
		}
		start, end = trimASCIIWhitespaceSpan(text, start+1, end-1)
	}
	return start, end
}

func trimASCIIWhitespaceSpan(text string, start, end int) (int, int) {
	for start < end && isASCIIWhitespace(text[start]) {
		start++
	}
	for end > start && isASCIIWhitespace(text[end-1]) {
		end--
	}
	return start, end
}

func splitsASCIIWord(text string, start, end int) bool {
	if start < 0 || end > len(text) || start >= end {
		return false
	}
	if start > 0 && isASCIIAlphaNum(text[start-1]) && isASCIIAlphaNum(text[start]) &&
		!isPrecededByStringEscape(text, start) {
		return true
	}
	if end < len(text) && isASCIIAlphaNum(text[end-1]) && isASCIIAlphaNum(text[end]) {
		return true
	}
	return false
}

// isPrecededByStringEscape reports whether text[start-1] finishes an escaped
// sequence such as \n, \r, \t, \b, \f, \v, \xXX, or \uXXXX rather than
// continuing an adjacent ASCII word.
func isPrecededByStringEscape(text string, start int) bool {
	if start >= 2 {
		switch text[start-1] {
		case 'n', 'r', 't', 'b', 'f', 'v':
			if hasOddPrecedingBackslashes(text, start-1) {
				return true
			}
		}
	}
	if start >= 4 && (text[start-3] == 'x' || text[start-3] == 'X') &&
		hasOddPrecedingBackslashes(text, start-3) &&
		isHexDigits(text[start-2:start]) {
		return true
	}
	if start >= 6 && text[start-5] == 'u' &&
		hasOddPrecedingBackslashes(text, start-5) &&
		isHexDigits(text[start-4:start]) {
		return true
	}
	return false
}

func hasOddPrecedingBackslashes(text string, index int) bool {
	count := 0
	for pos := index - 1; pos >= 0 && text[pos] == '\\'; pos-- {
		count++
	}
	return count%2 == 1
}

func isHexDigits(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		ch := value[index]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func isToolNameCandidate(value string, declaredTools map[string]struct{}) bool {
	if isKnownVendorSecretShape(value) {
		return false
	}
	if canonicalMCPToolNamePattern.MatchString(value) {
		return true
	}
	if len(declaredTools) == 0 {
		return false
	}
	_, declared := declaredTools[value]
	return declared
}

func isKnownVendorSecretShape(value string) bool {
	return isPEMPrivateKey(value) || isJWT(value) || knownVendorSecretPattern.MatchString(value)
}

func isPEMPrivateKey(value string) bool {
	return strings.Contains(value, "BEGIN") && strings.Contains(value, "PRIVATE KEY")
}

func isJWT(value string) bool {
	return jwtSecretPattern.MatchString(value)
}

func isAstrLinkLocalToken(value string) bool {
	return astrLinkLocalTokenPattern.MatchString(value)
}

func isShortLowercaseASCIIWord(value string) bool {
	if len(value) == 0 || len(value) > maxShortLowercaseSecret {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < 'a' || value[index] > 'z' {
			return false
		}
	}
	return true
}

func isPlaceholderSecret(value string) bool {
	if isPEMPrivateKey(value) || isJWT(value) || isAstrLinkLocalToken(value) ||
		hasCredentialedURL(value) || hasMultiParamPairs(value) {
		return false
	}
	candidate, lhsSecret := extractAssignedValue(value)
	if lhsSecret {
		return false
	}
	if candidate == "" {
		return true
	}
	if isPEMPrivateKey(candidate) || isJWT(candidate) || isAstrLinkLocalToken(candidate) ||
		hasCredentialedURL(candidate) || hasMultiParamPairs(candidate) {
		return false
	}
	if isRepeatedPlaceholderChars(candidate) || isNaturalPlaceholder(KindEmail, candidate) {
		return true
	}
	// Complex human passwords with symbol punctuation (e.g. MyTestPass!2024 or
	// Test#Pass99) are not dummy identifier placeholders.
	if hasPasswordSymbol(candidate) {
		return false
	}
	tokens := splitAlphaNumTokens(candidate)
	if len(tokens) == 0 {
		return false
	}
	if !hasPlaceholderStopwordToken(tokens) {
		return false
	}
	return !hasHighEntropyCredential(candidate)
}

// hasCredentialedURL reports whether value contains a URL/DSN with userinfo
// (scheme://userinfo@host), such as postgres://user:pass@test-db:5432/app or
// redis://:K9#mP2!xQ8vR@test.redis.internal:6379/0. Passwords inside userinfo
// may contain '#' or '@', so we locate the last '@' before whitespace and
// verify a host follows it.
func hasCredentialedURL(value string) bool {
	schemeSep := strings.Index(value, "://")
	if schemeSep <= 0 {
		return false
	}
	authority := value[schemeSep+3:]
	if end := strings.IndexAny(authority, "/ \t\r\n"); end >= 0 {
		authority = authority[:end]
	}
	at := strings.LastIndexByte(authority, '@')
	return at > 0 && at+1 < len(authority)
}

// hasMultiParamPairs reports whether value contains a multi-parameter query or
// connection string (&key=val, ;key=val, or whitespace-separated k1=v1 k2=v2),
// such as token=RealSecret99!&env=test or host=test.db password=RealSecret99.
func hasMultiParamPairs(value string) bool {
	seenEq := false
	for index := 0; index < len(value); index++ {
		ch := value[index]
		if ch == '=' {
			seenEq = true
			continue
		}
		if ch != '&' && ch != ';' && !(seenEq && (ch == ' ' || ch == '\t')) {
			continue
		}
		rest := strings.TrimLeft(value[index+1:], " \t")
		eq := strings.IndexByte(rest, '=')
		if eq > 0 {
			nextDelim := strings.IndexAny(rest, "&; \t")
			if nextDelim < 0 || eq < nextDelim {
				return true
			}
		}
	}
	return false
}

func hasPasswordSymbol(value string) bool {
	if strings.HasPrefix(value, "${") && strings.HasSuffix(value, "}") {
		return false
	}
	return strings.ContainsAny(value, "#$!@%^&*")
}

// extractAssignedValue strips a leading key assignment (such as
// DEEPSEEK_API_KEY: 'test-key' or api_key="your_api_key") when the model span
// covers both key and value, so stopwords in the key name do not mask a real
// secret value. If the left-hand side itself looks like a vendor or
// high-entropy credential (e.g. AKIAIOSFODNN7REALKEY:test), lhsSecret is true
// so the caller never drops the span.
func extractAssignedValue(value string) (candidate string, lhsSecret bool) {
	if strings.Contains(value, "://") {
		return value, false
	}
	sep := strings.IndexAny(value, "=:")
	if sep <= 0 || sep >= len(value)-1 {
		return value, false
	}
	if value[sep] == '=' && value[sep+1] == '=' {
		return value, false
	}
	lhsStart, lhsEnd := trimSpanWrappers(value, 0, sep, false)
	if lhsStart >= lhsEnd || lhsEnd-lhsStart > maxAssignmentKeyBytes {
		return value, false
	}
	lhs := value[lhsStart:lhsEnd]
	if isGenuineVendorSecret(lhs) || hasHighEntropyCredential(lhs) || looksLikeCredentialLHS(lhs) {
		return value, true
	}
	if !isAssignmentKey(lhs) {
		return value, false
	}
	rhsStart, rhsEnd := trimASCIIWhitespaceSpan(value, sep+1, len(value))
	if rhsStart >= rhsEnd {
		return value, false
	}
	rhsStart, rhsEnd = trimSpanWrappers(value, rhsStart, rhsEnd, false)
	if rhsStart >= rhsEnd {
		return "", false
	}
	rhs := value[rhsStart:rhsEnd]
	if len(rhs) > len("bearer ") && strings.EqualFold(rhs[:len("bearer ")], "bearer ") {
		rhs = strings.TrimSpace(rhs[len("bearer "):])
	}
	return rhs, false
}

func isGenuineVendorSecret(value string) bool {
	if !isKnownVendorSecretShape(value) {
		return false
	}
	if isPEMPrivateKey(value) || isJWT(value) || isAstrLinkLocalToken(value) {
		return true
	}
	tokens := splitAlphaNumTokens(value)
	if !hasPlaceholderStopwordToken(tokens) {
		return true
	}
	return hasHighEntropyCredential(value)
}

// looksLikeCredentialLHS catches shorter (12-15 char) high-entropy Basic-Auth
// IDs or tokens on the left of ':' / '=' (e.g. usr9xK2mP7qR:test) so they are
// never discarded as config keys.
func looksLikeCredentialLHS(lhs string) bool {
	for _, token := range splitAlphaNumTokens(lhs) {
		if len(token) < 12 {
			continue
		}
		upperCount, lowerCount, digitCount := countASCIIClasses(token)
		if digitCount >= 2 && (upperCount > 0 || lowerCount > 0) && shannonEntropy(token) >= 3.0 {
			return true
		}
	}
	return false
}

func isAssignmentKey(value string) bool {
	if value == "" || !isASCIIAlpha(value[0]) && value[0] != '_' {
		return false
	}
	for index := 1; index < len(value); index++ {
		ch := value[index]
		if !isASCIIAlphaNum(ch) && ch != '_' && ch != '-' && ch != '.' {
			return false
		}
	}
	return true
}

func isRepeatedPlaceholderChars(value string) bool {
	runes := []rune(value)
	if len(runes) < 3 {
		return false
	}
	first := runes[0]
	switch first {
	case '*', '•', 'x', 'X':
	default:
		return false
	}
	for _, r := range runes[1:] {
		if r != first {
			return false
		}
	}
	return true
}

func splitAlphaNumTokens(value string) []string {
	var tokens []string
	start := -1
	for index := 0; index < len(value); index++ {
		if isASCIIAlphaNum(value[index]) {
			if start < 0 {
				start = index
			}
			continue
		}
		if start >= 0 {
			tokens = append(tokens, value[start:index])
			start = -1
		}
	}
	if start >= 0 {
		tokens = append(tokens, value[start:])
	}
	return tokens
}

func hasPlaceholderStopwordToken(tokens []string) bool {
	catalog := secretStopwords()
	for _, token := range tokens {
		if isStopwordToken(token, catalog) {
			return true
		}
	}
	if len(catalog.multi) == 0 || len(tokens) < 2 {
		return false
	}
	lowered := make([]string, len(tokens))
	for index, token := range tokens {
		lowered[index] = strings.ToLower(token)
	}
	return matchesMultiStopword(lowered, catalog.multi)
}

func isStopwordToken(token string, catalog secretStopwordCatalog) bool {
	lower := strings.ToLower(token)
	if isSingleStopwordOrRepeatedX(lower, catalog.single) {
		return true
	}
	// Catch stopword+digits tokens such as test123, fake001, dummy42, xxxx1234.
	trimmedDigits := strings.TrimRightFunc(lower, func(r rune) bool {
		return r >= '0' && r <= '9'
	})
	if len(trimmedDigits) > 0 && len(trimmedDigits) < len(lower) &&
		isSingleStopwordOrRepeatedX(trimmedDigits, catalog.single) {
		return true
	}
	// Only camelCase-split readable identifier tokens (letters with optional
	// trailing digits) so random mixed-case base64 secrets never split.
	if chunks := splitReadableCamelToken(token); len(chunks) >= 2 {
		lowered := make([]string, len(chunks))
		for index, chunk := range chunks {
			lc := strings.ToLower(chunk)
			if isSingleStopwordOrRepeatedX(lc, catalog.single) {
				return true
			}
			lowered[index] = lc
		}
		if matchesMultiStopword(lowered, catalog.multi) {
			return true
		}
	}
	return false
}

func isSingleStopwordOrRepeatedX(lower string, single map[string]struct{}) bool {
	if _, ok := single[lower]; ok {
		return true
	}
	return isRepeatedX(lower)
}

func isRepeatedX(lower string) bool {
	if len(lower) < 4 {
		return false
	}
	for index := 0; index < len(lower); index++ {
		if lower[index] != 'x' && lower[index] != 'X' {
			return false
		}
	}
	return true
}

func matchesMultiStopword(words []string, multi [][]string) bool {
	for _, phrase := range multi {
		if len(words) < len(phrase) {
			continue
		}
		for start := 0; start <= len(words)-len(phrase); start++ {
			match := true
			for offset := range phrase {
				if words[start+offset] != phrase[offset] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}

// splitReadableCamelToken splits a human-authored camelCase or PascalCase
// identifier (such as testApiKey, TestDeepSeekKey123, or myFakeAPIKey) into
// word chunks. Tokens with interspersed digits or excessive single-letter case
// flips return nil so random base64/API credentials are never split.
func splitReadableCamelToken(token string) []string {
	if len(token) < 3 || !isASCIIAlpha(token[0]) {
		return nil
	}
	// Digits may only appear as a trailing suffix.
	letterEnd := len(token)
	for letterEnd > 0 && isASCIIDigit(token[letterEnd-1]) {
		letterEnd--
	}
	letters := token[:letterEnd]
	if len(letters) < 3 {
		return nil
	}
	for index := 0; index < len(letters); index++ {
		if !isASCIIAlpha(letters[index]) {
			return nil
		}
	}
	var chunks []string
	start := 0
	for index := 1; index < len(letters); index++ {
		prevUpper := isASCIIUpper(letters[index-1])
		currUpper := isASCIIUpper(letters[index])
		nextLower := index+1 < len(letters) && isASCIILower(letters[index+1])
		if (!prevUpper && currUpper) || (prevUpper && currUpper && nextLower) {
			chunks = append(chunks, letters[start:index])
			start = index
		}
	}
	chunks = append(chunks, letters[start:])
	if len(chunks) < 2 || len(chunks) > 6 {
		return nil
	}
	for index, chunk := range chunks {
		if len(chunk) < 2 && !(index == 0 && len(chunk) == 1) {
			return nil
		}
	}
	return chunks
}

func hasHighEntropyCredential(value string) bool {
	if hasNonTrivialUUID(value) {
		return true
	}
	return hasHighEntropyCredentialTokens(value, splitAlphaNumTokens(value))
}

func hasNonTrivialUUID(value string) bool {
	matches := uuidPattern.FindAllStringSubmatch(value, -1)
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		hexOnly := strings.ReplaceAll(match[1], "-", "")
		if shannonEntropy(strings.ToLower(hexOnly)) >= minUUIDHexEntropy {
			return true
		}
	}
	return false
}

func hasHighEntropyCredentialTokens(raw string, tokens []string) bool {
	catalog := secretStopwords()
	var credChunks strings.Builder
	var vendorPayload strings.Builder
	isVendor := isKnownVendorSecretShape(raw)
	hasCredChunk := false
	for _, token := range tokens {
		if isStopwordToken(token, catalog) {
			continue
		}
		if isKnownVendorSecretShape(token) && !isRepeatedPlaceholderChars(token) && shannonEntropy(token) >= 2.5 {
			return true
		}
		if isHighEntropySingleToken(token) {
			return true
		}
		if isCredentialChunk(token) {
			hasCredChunk = true
			credChunks.WriteString(token)
		}
		if isVendor && !isVendorPrefixToken(token) {
			vendorPayload.WriteString(token)
		}
	}
	if credChunks.Len() > 0 && isHighEntropySingleToken(credChunks.String()) {
		return true
	}
	// A vendor-prefixed key using base64url (- / _) may split into a mix of
	// alnum/mixed-case chunks and short single-class chunks around a stopword.
	if isVendor && hasCredChunk && vendorPayload.Len() > 0 && isHighEntropySingleToken(vendorPayload.String()) {
		return true
	}
	return false
}

func isVendorPrefixToken(token string) bool {
	switch strings.ToLower(token) {
	case "sk", "proj", "ant", "ghp", "gho", "ghu", "ghs", "ghr", "github", "pat", "astr":
		return true
	default:
		return false
	}
}

func isHighEntropySingleToken(token string) bool {
	if len(token) < minCredentialTokenLen {
		return false
	}
	upperCount, lowerCount, digitCount := countASCIIClasses(token)
	// 16+ char alphanumeric token with letters and digits (e.g. hex keys,
	// Stripe/OpenAI base62 keys, truncated AWS/vendor keys).
	if digitCount > 0 && (upperCount > 0 || lowerCount > 0) {
		return shannonEntropy(token) >= minCredentialEntropy
	}
	// 20+ char digit-free mixed-case random base62 key (e.g. Stripe keys
	// without digits), excluding readable camelCase/PascalCase phrases.
	if len(token) >= minDigitFreeMixedCredLen && upperCount >= 2 && lowerCount >= 2 &&
		splitReadableCamelToken(token) == nil {
		return shannonEntropy(token) >= minDigitFreeMixedEntropy
	}
	return false
}

// isCredentialChunk reports whether a delimited segment looks like part of a
// generated secret (mixing letters and digits, or non-TitleCase mixed case)
// rather than an ordinary prose/label word such as "deepseek", "api", or "key".
func isCredentialChunk(token string) bool {
	if len(token) < 2 {
		return false
	}
	upperCount, lowerCount, digitCount := countASCIIClasses(token)
	if digitCount > 0 && (upperCount > 0 || lowerCount > 0) {
		return true
	}
	if upperCount > 0 && lowerCount > 0 && splitReadableCamelToken(token) == nil {
		return upperCount >= 2 || !isASCIIUpper(token[0])
	}
	return false
}

func countASCIIClasses(token string) (upperCount, lowerCount, digitCount int) {
	for index := 0; index < len(token); index++ {
		ch := token[index]
		switch {
		case ch >= 'A' && ch <= 'Z':
			upperCount++
		case ch >= 'a' && ch <= 'z':
			lowerCount++
		case ch >= '0' && ch <= '9':
			digitCount++
		}
	}
	return upperCount, lowerCount, digitCount
}

// collectDeclaredTools extracts tool, function, and namespace names declared in
// the request's tool definitions so local-model false positives on tool names
// referenced inside code, messages, or tool arguments can be discarded.
func collectDeclaredTools(protocol contract.ProtocolID, root map[string]any) map[string]struct{} {
	var names map[string]struct{}
	add := func(raw any) {
		name, ok := raw.(string)
		if !ok || name == "" || len(name) > maxDeclaredToolNameBytes {
			return
		}
		if strings.IndexFunc(name, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '\r'
		}) >= 0 {
			return
		}
		if isKnownVendorSecretShape(name) {
			return
		}
		if names == nil {
			names = make(map[string]struct{})
		}
		names[name] = struct{}{}
	}
	addStringSlice := func(raw any) {
		list, ok := raw.([]any)
		if !ok {
			return
		}
		for _, item := range list {
			add(item)
		}
	}

	var collectResponsesTools func(raw any, depth int)
	collectResponsesTools = func(raw any, depth int) {
		if depth > maxJSONDepth {
			return
		}
		list, ok := raw.([]any)
		if !ok {
			return
		}
		for _, item := range list {
			tool, ok := item.(map[string]any)
			if !ok {
				continue
			}
			add(tool["name"])
			add(tool["server_label"])
			if fn, ok := tool["function"].(map[string]any); ok {
				add(fn["name"])
			}
			if nested, exists := tool["tools"]; exists {
				collectResponsesTools(nested, depth+1)
			}
			if allowed, exists := tool["allowed_tools"]; exists {
				addStringSlice(allowed)
				if allowedMap, ok := allowed.(map[string]any); ok {
					addStringSlice(allowedMap["tool_names"])
				}
			}
			if approval, ok := tool["require_approval"].(map[string]any); ok {
				for _, key := range []string{"never", "always"} {
					if branch, ok := approval[key].(map[string]any); ok {
						addStringSlice(branch["tool_names"])
					}
				}
			}
		}
	}

	switch protocol {
	case contract.ProtocolOpenAIResponses, contract.ProtocolOpenAIResponsesCompact:
		collectResponsesTools(root["tools"], 0)
		if input, ok := root["input"].([]any); ok {
			for _, item := range input {
				record, ok := item.(map[string]any)
				if !ok {
					continue
				}
				switch record["type"] {
				case "additional_tools", "tool_search_output":
					collectResponsesTools(record["tools"], 0)
				case "mcp_list_tools":
					add(record["server_label"])
					collectResponsesTools(record["tools"], 0)
				}
			}
		}
	case contract.ProtocolOpenAIChat:
		if tools, ok := root["tools"].([]any); ok {
			for _, item := range tools {
				tool, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if fn, ok := tool["function"].(map[string]any); ok {
					add(fn["name"])
				}
				if custom, ok := tool["custom"].(map[string]any); ok {
					add(custom["name"])
				}
				add(tool["name"])
			}
		}
		if functions, ok := root["functions"].([]any); ok {
			for _, item := range functions {
				if fn, ok := item.(map[string]any); ok {
					add(fn["name"])
				}
			}
		}
	case contract.ProtocolAnthropicMessages:
		if tools, ok := root["tools"].([]any); ok {
			for _, item := range tools {
				tool, ok := item.(map[string]any)
				if !ok {
					continue
				}
				add(tool["name"])
				add(tool["mcp_server_name"])
			}
		}
		if servers, ok := root["mcp_servers"].([]any); ok {
			for _, item := range servers {
				if server, ok := item.(map[string]any); ok {
					add(server["name"])
				}
			}
		}
	case contract.ProtocolGoogleGenerateContent:
		if tools, ok := root["tools"].([]any); ok {
			for _, item := range tools {
				tool, ok := item.(map[string]any)
				if !ok {
					continue
				}
				for _, key := range []string{"functionDeclarations", "function_declarations"} {
					if decls, ok := tool[key].([]any); ok {
						for _, entry := range decls {
							if decl, ok := entry.(map[string]any); ok {
								add(decl["name"])
							}
						}
					}
				}
			}
		}
	}
	return names
}

func isASCIIWhitespace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r'
}

func isASCIIUpper(ch byte) bool {
	return ch >= 'A' && ch <= 'Z'
}

func isASCIILower(ch byte) bool {
	return ch >= 'a' && ch <= 'z'
}

func isASCIIAlpha(ch byte) bool {
	return isASCIIUpper(ch) || isASCIILower(ch)
}

func isASCIIAlphaNum(ch byte) bool {
	return isASCIIAlpha(ch) || isASCIIDigit(ch)
}
