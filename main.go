package main

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"
)

//go:embed docs/*
var docsFS embed.FS

type convertRequest struct {
	Format string `json:"format"`
	Input  string `json:"input"`
}

type convertResponse struct {
	Format     string            `json:"format"`
	Converted  []convertedResult `json:"converted"`
	Skipped    []skippedResult   `json:"skipped"`
	Output     any               `json:"output,omitempty"`
	OutputText string            `json:"outputText,omitempty"`
}

type convertedResult struct {
	SourceName string `json:"sourceName"`
	SourcePath string `json:"sourcePath,omitempty"`
	Email      string `json:"email,omitempty"`
	Name       string `json:"name,omitempty"`
	ExpiresAt  string `json:"expiresAt,omitempty"`
}

type skippedResult struct {
	SourceName string `json:"sourceName"`
	Path       string `json:"path,omitempty"`
	Reason     string `json:"reason"`
}

type sessionCandidate struct {
	Value      map[string]any
	SourceName string
	Path       string
}

type convertedSession struct {
	SourceName     string
	SourcePath     string
	Email          string
	Name           string
	ExpiresAt      string
	CPA            any
	Sub2APIAccount any
}

type convertOptions struct {
	Now        time.Time
	SourceName string
	SourcePath string
}

func main() {
	port := flag.String("port", "9090", "port to listen on")
	flag.Parse()

	staticRoot, err := fs.Sub(docsFS, "docs")
	if err != nil {
		log.Fatalf("prepare embedded assets: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/healthz", healthHandler)
	mux.HandleFunc("/api/convert", convertHandler)
	mux.Handle("/", http.FileServer(http.FS(staticRoot)))

	addr := ":" + strings.TrimSpace(*port)
	log.Printf("listening on http://127.0.0.1%s", addr)
	if err := http.ListenAndServe(addr, logRequests(mux)); err != nil {
		log.Fatal(err)
	}
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s (%s)", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}

func convertHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	var req convertRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON request body"})
		return
	}

	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "sub2api"
	}
	if format != "sub2api" && format != "cpa" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format must be sub2api or cpa"})
		return
	}

	response, err := convertFromText(req.Input, format, time.Now().UTC())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, response)
}

func convertFromText(text, format string, now time.Time) (convertResponse, error) {
	sources, err := parseInputDocuments(text)
	if err != nil {
		return convertResponse{}, err
	}

	converted := make([]convertedSession, 0, len(sources))
	skipped := make([]skippedResult, 0)

	for index, item := range sources {
		session, err := convertSession(item.Value, convertOptions{
			Now:        now,
			SourceName: item.SourceName,
			SourcePath: firstNonEmpty(item.Path, fmt.Sprintf("$[%d]", index)),
		})
		if err != nil {
			skipped = append(skipped, skippedResult{
				SourceName: item.SourceName,
				Path:       item.Path,
				Reason:     err.Error(),
			})
			continue
		}
		converted = append(converted, session)
	}

	if len(sources) == 0 {
		skipped = append(skipped, skippedResult{
			SourceName: "pasted-json",
			Path:       "$",
			Reason:     "未找到包含 accessToken 和 user/email 的 session 对象",
		})
	}

	output := buildOutputDocument(format, converted, now)
	outputText := ""
	if output != nil {
		payload, err := json.MarshalIndent(output, "", "  ")
		if err != nil {
			return convertResponse{}, err
		}
		outputText = string(payload)
	}

	response := convertResponse{
		Format:     format,
		Converted:  make([]convertedResult, 0, len(converted)),
		Skipped:    skipped,
		Output:     output,
		OutputText: outputText,
	}
	for _, item := range converted {
		response.Converted = append(response.Converted, convertedResult{
			SourceName: item.SourceName,
			SourcePath: item.SourcePath,
			Email:      item.Email,
			Name:       item.Name,
			ExpiresAt:  item.ExpiresAt,
		})
	}

	return response, nil
}

func buildOutputDocument(format string, converted []convertedSession, now time.Time) any {
	if len(converted) == 0 {
		return nil
	}

	switch format {
	case "cpa":
		if len(converted) == 1 {
			return converted[0].CPA
		}
		items := make([]any, 0, len(converted))
		for _, item := range converted {
			items = append(items, item.CPA)
		}
		return items
	default:
		accounts := make([]any, 0, len(converted))
		for _, item := range converted {
			accounts = append(accounts, item.Sub2APIAccount)
		}
		return map[string]any{
			"exported_at": normalizeTimestamp(now),
			"proxies":     []any{},
			"accounts":    accounts,
		}
	}
}

func parseInputDocuments(text string) ([]sessionCandidate, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}

	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return nil, fmt.Errorf("JSON 解析失败: %w", err)
	}

	return collectSessionLikeObjects(parsed, "pasted-json"), nil
}

func collectSessionLikeObjects(value any, sourceName string) []sessionCandidate {
	found := make([]sessionCandidate, 0)

	var visit func(item any, path string)
	visit = func(item any, path string) {
		switch typed := item.(type) {
		case map[string]any:
			token := firstNonEmpty(
				typed["accessToken"],
				typed["access_token"],
				nestedValue(typed, "token", "accessToken"),
				nestedValue(typed, "credentials", "access_token"),
			)
			hasUser := isMap(typed["user"]) || firstNonEmpty(typed["email"], typed["name"]) != ""
			if token != "" && hasUser {
				found = append(found, sessionCandidate{
					Value:      typed,
					SourceName: sourceName,
					Path:       path,
				})
				return
			}

			for key, child := range typed {
				if key == "accessToken" || key == "access_token" || key == "sessionToken" {
					continue
				}
				visit(child, path+"."+key)
			}
		case []any:
			for index, child := range typed {
				visit(child, fmt.Sprintf("%s[%d]", path, index))
			}
		}
	}

	visit(value, "$")
	return found
}

func convertSession(record map[string]any, options convertOptions) (convertedSession, error) {
	accessToken := firstNonEmpty(
		record["accessToken"],
		record["access_token"],
		nestedValue(record, "token", "accessToken"),
		nestedValue(record, "credentials", "access_token"),
	)
	if accessToken == "" {
		return convertedSession{}, errors.New("缺少 accessToken")
	}

	sessionToken := firstNonEmpty(
		record["sessionToken"],
		record["session_token"],
		nestedValue(record, "token", "sessionToken"),
		nestedValue(record, "token", "session_token"),
		nestedValue(record, "credentials", "session_token"),
	)
	refreshToken := firstNonEmpty(
		record["refreshToken"],
		record["refresh_token"],
		nestedValue(record, "token", "refreshToken"),
		nestedValue(record, "token", "refresh_token"),
		nestedValue(record, "credentials", "refresh_token"),
	)
	inputIDToken := firstNonEmpty(
		record["idToken"],
		record["id_token"],
		nestedValue(record, "token", "idToken"),
		nestedValue(record, "token", "id_token"),
		nestedValue(record, "credentials", "id_token"),
	)

	payload := parseJWTPayload(accessToken)
	idPayload := parseJWTPayload(inputIDToken)
	auth := getOpenAISection(payload, "https://api.openai.com/auth")
	idAuth := getOpenAISection(idPayload, "https://api.openai.com/auth")
	profile := getOpenAISection(payload, "https://api.openai.com/profile")

	expiresAt := firstNonEmpty(
		normalizeTimestamp(record["expires"]),
		normalizeTimestamp(record["expired"]),
		normalizeTimestamp(record["expires_at"]),
		timestampFromUnixSeconds(nestedValue(payload, "exp")),
	)
	email := firstNonEmpty(
		nestedValue(record, "user", "email"),
		record["email"],
		nestedValue(record, "credentials", "email"),
		profile["email"],
		idPayload["email"],
		payload["email"],
	)
	accountID := firstNonEmpty(
		nestedValue(record, "account", "id"),
		record["account_id"],
		nestedValue(record, "credentials", "chatgpt_account_id"),
		auth["chatgpt_account_id"],
		idAuth["chatgpt_account_id"],
	)
	userID := firstNonEmpty(
		nestedValue(record, "user", "id"),
		record["user_id"],
		auth["chatgpt_user_id"],
		auth["user_id"],
		idAuth["chatgpt_user_id"],
		idAuth["user_id"],
	)
	planType := firstNonEmpty(
		nestedValue(record, "account", "planType"),
		nestedValue(record, "account", "plan_type"),
		record["plan_type"],
		nestedValue(record, "credentials", "plan_type"),
		auth["chatgpt_plan_type"],
		idAuth["chatgpt_plan_type"],
	)

	exportedAt := normalizeTimestamp(options.Now)
	expiresIn := getExpiresIn(expiresAt, options.Now)
	sourceName := firstNonEmpty(options.SourceName, "pasted-json")
	name := firstNonEmpty(email, sourceName, "ChatGPT Account")
	syntheticIDToken := ""
	if inputIDToken == "" {
		syntheticIDToken = buildSyntheticCodexIDToken(email, accountID, planType, userID, expiresAt, options.Now)
	}
	idToken := firstNonEmpty(inputIDToken, syntheticIDToken)

	cpa := stripUnavailable(map[string]any{
		"type":               "codex",
		"account_id":         accountID,
		"chatgpt_account_id": accountID,
		"email":              email,
		"name":               name,
		"plan_type":          planType,
		"chatgpt_plan_type":  planType,
		"id_token":           idToken,
		"id_token_synthetic": syntheticIDToken != "",
		"access_token":       accessToken,
		"refresh_token":      refreshToken,
		"session_token":      sessionToken,
		"last_refresh":       exportedAt,
		"expired":            expiresAt,
		"disabled":           boolValue(record["disabled"]),
	})

	sub2apiAccount := stripUnavailable(map[string]any{
		"name":        firstNonEmpty(name, email, sourceName, "ChatGPT Account"),
		"platform":    "openai",
		"type":        "oauth",
		"concurrency": 10,
		"priority":    1,
		"credentials": map[string]any{
			"access_token":       accessToken,
			"chatgpt_account_id": accountID,
			"chatgpt_user_id":    userID,
			"email":              email,
			"expires_at":         expiresAt,
			"expires_in":         expiresIn,
			"plan_type":          planType,
		},
		"extra": map[string]any{
			"email":         email,
			"email_key":     toEmailKey(email),
			"name":          name,
			"auth_provider": firstNonEmpty(record["authProvider"], record["auth_provider"]),
			"source":        "chatgpt_web_session",
			"last_refresh":  exportedAt,
		},
	})

	return convertedSession{
		SourceName:     sourceName,
		SourcePath:     options.SourcePath,
		Email:          email,
		Name:           name,
		ExpiresAt:      expiresAt,
		CPA:            cpa,
		Sub2APIAccount: sub2apiAccount,
	}, nil
}

func parseJWTPayload(token string) map[string]any {
	if strings.TrimSpace(token) == "" {
		return map[string]any{}
	}

	segments := strings.Split(token, ".")
	if len(segments) < 2 {
		return map[string]any{}
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(segments[1])
	if err != nil {
		return map[string]any{}
	}

	var payload map[string]any
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		return map[string]any{}
	}

	return payload
}

func buildSyntheticCodexIDToken(email, accountID, planType, userID, expiresAt string, now time.Time) string {
	if accountID == "" {
		return ""
	}

	nowUnix := now.UTC().Unix()
	authInfo := map[string]any{
		"chatgpt_account_id": accountID,
	}
	expires := epochSecondsFromValue(expiresAt)
	if expires == 0 {
		expires = nowUnix + 90*24*60*60
	}
	if planType != "" {
		authInfo["chatgpt_plan_type"] = planType
	}
	if userID != "" {
		authInfo["chatgpt_user_id"] = userID
		authInfo["user_id"] = userID
	}

	payload := map[string]any{
		"iat":                         nowUnix,
		"exp":                         expires,
		"https://api.openai.com/auth": authInfo,
	}
	if email != "" {
		payload["email"] = email
	}

	headerPart := encodeBase64URLJSON(map[string]any{
		"alg":           "none",
		"typ":           "JWT",
		"cpa_synthetic": true,
	})
	payloadPart := encodeBase64URLJSON(payload)
	return headerPart + "." + payloadPart + "."
}

func encodeBase64URLJSON(value any) string {
	data, _ := json.Marshal(value)
	return base64.RawURLEncoding.EncodeToString(data)
}

func getOpenAISection(payload map[string]any, key string) map[string]any {
	if section, ok := payload[key].(map[string]any); ok {
		return section
	}
	return map[string]any{}
}

func normalizeTimestamp(value any) string {
	switch typed := value.(type) {
	case time.Time:
		if typed.IsZero() {
			return ""
		}
		return typed.UTC().Format(time.RFC3339Nano)
	case float64:
		return normalizeNumericTimestamp(typed)
	case float32:
		return normalizeNumericTimestamp(float64(typed))
	case int:
		return normalizeNumericTimestamp(float64(typed))
	case int64:
		return normalizeNumericTimestamp(float64(typed))
	case int32:
		return normalizeNumericTimestamp(float64(typed))
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return normalizeNumericTimestamp(parsed)
		}
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return ""
		}
		if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
			return parsed.UTC().Format(time.RFC3339Nano)
		}
		if parsed, err := time.Parse(time.RFC3339, text); err == nil {
			return parsed.UTC().Format(time.RFC3339Nano)
		}
		if unix, err := time.Parse("2006-01-02 15:04:05", text); err == nil {
			return unix.UTC().Format(time.RFC3339Nano)
		}
		if milliseconds, err := time.Parse("2006-01-02", text); err == nil {
			return milliseconds.UTC().Format(time.RFC3339Nano)
		}
	}

	return ""
}

func normalizeNumericTimestamp(value float64) string {
	if value == 0 {
		return ""
	}
	milliseconds := value
	if value <= 1e11 {
		milliseconds = value * 1000
	}
	seconds := int64(milliseconds / 1000)
	nanos := int64(milliseconds*1e6) % int64(time.Second)
	return time.Unix(seconds, nanos).UTC().Format(time.RFC3339Nano)
}

func timestampFromUnixSeconds(value any) string {
	numeric, ok := numberValue(value)
	if !ok {
		return ""
	}
	return time.Unix(int64(numeric), 0).UTC().Format(time.RFC3339Nano)
}

func epochSecondsFromValue(value any) int64 {
	if numeric, ok := numberValue(value); ok {
		if numeric > 1e11 {
			return int64(numeric / 1000)
		}
		return int64(numeric)
	}

	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "" || text == "<nil>" {
		return 0
	}

	if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return parsed.Unix()
	}
	if parsed, err := time.Parse(time.RFC3339, text); err == nil {
		return parsed.Unix()
	}
	return 0
}

func getExpiresIn(expiresAt string, now time.Time) any {
	if expiresAt == "" {
		return nil
	}

	expires, err := time.Parse(time.RFC3339Nano, expiresAt)
	if err != nil {
		return nil
	}

	seconds := int(expires.Sub(now).Seconds())
	if seconds < 0 {
		seconds = 0
	}
	return seconds
}

func stripUnavailable(value any) any {
	switch typed := value.(type) {
	case nil:
		return nil
	case string:
		if typed == "" {
			return nil
		}
		return typed
	case []any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			sanitized := stripUnavailable(item)
			if sanitized != nil {
				items = append(items, sanitized)
			}
		}
		return items
	case map[string]any:
		items := make(map[string]any)
		for key, item := range typed {
			sanitized := stripUnavailable(item)
			if sanitized != nil {
				items[key] = sanitized
			}
		}
		if len(items) == 0 {
			return nil
		}
		return items
	default:
		return value
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
}

func isMap(value any) bool {
	_, ok := value.(map[string]any)
	return ok
}

func nestedValue(value any, keys ...string) any {
	current := value
	for _, key := range keys {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = object[key]
	}
	return current
}

func firstNonEmpty(values ...any) string {
	for _, value := range values {
		switch typed := value.(type) {
		case string:
			text := strings.TrimSpace(typed)
			if text != "" {
				return text
			}
		}
	}
	return ""
}

func numberValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	}
	return 0, false
}

func boolValue(value any) any {
	boolean, ok := value.(bool)
	if !ok || !boolean {
		return nil
	}
	return true
}

func toEmailKey(email string) string {
	if strings.TrimSpace(email) == "" {
		return ""
	}

	var builder strings.Builder
	lastUnderscore := false
	for _, char := range strings.ToLower(strings.TrimSpace(email)) {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') {
			builder.WriteRune(char)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			builder.WriteByte('_')
			lastUnderscore = true
		}
	}

	result := strings.Trim(builder.String(), "_")
	return result
}
