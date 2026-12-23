package webserver

import (
	"context"
	"time"

	"memo/internal/agent"
	"memo/internal/agentcli"
	"memo/internal/api"
	"memo/internal/browserengine"
	"memo/internal/config"
	"memo/internal/livemode"
	"memo/internal/llama"
	"memo/internal/mail"
	"memo/internal/memory"
	"memo/internal/models"
	"memo/internal/modelstore"
	"memo/internal/observer"
	"memo/internal/orchestra"
	"memo/internal/proactive"
	"memo/internal/provider"
	"memo/internal/sessions"
	"memo/internal/skill"
	"memo/internal/stats"
	"memo/internal/stt"
	"memo/internal/taskloop"
	"memo/internal/tts"
	"memo/internal/updater"
	"memo/internal/whatsapp"
)

// swarmStubBridge is a FullBridge used only by handlers_swarm_test.go.
// Non-swarm methods are no-ops; swarm methods delegate to optional funcs.
type swarmStubBridge struct {
	mockBridge
	token      string
	uiLanguage string
	authMode   string // "" = "token"
	tunnelUp   bool

	syncErr      error
	syncStatus   models.SyncStatus
	restoreErr   error
	restoredCopy string
	backupCopies []models.BackupCopy

	autoBackupOff bool

	// quota awareness for the chat stream
	quotaForError func(errText string) *models.QuotaSignal
	friendly      func(raw string) string
	quotaLow      func() *models.QuotaSignal
	warmed        int

	injectTask        func(listID, text string) (string, error)
	retryTask         func(listID string) error
	listRunningTasks  func() []taskloop.RunningTaskInfo
	getActivityStatus func() models.ActivityStatus

	navigateBrowserSession func(ctx context.Context, rawURL string) ([]byte, string, error)
	clickBrowserSession    func(ctx context.Context, x, y float64) ([]byte, string, error)
	scrollBrowserSession   func(ctx context.Context, dx, dy int) ([]byte, string, error)
	typeBrowserSession     func(ctx context.Context, text string, enter bool) ([]byte, string, error)
	closeBrowserSession    func() error
	browserSessionStatus   func(ctx context.Context) (bool, string)

	hostCreate   func(modelPath string) (string, error)
	addWorker    func(id, secret, myRPCAddress, label string) error
	removeWorker func(id string) error
	reorder      func(fromIdx, toIdx int) error
	setShare     func(id string, pct float64) error
	start        func(ctxSize int) error
	stop         func() error
	close        func() error
	hostStatus   func() interface{}
	join         func(code string) error
	leave        func() error
	joinStatus   func() interface{}
	status       func() interface{}
	synthesize   func(text string) ([]byte, error)

	modelFilesErr error

	sendMessageStream   func(ctx context.Context, userMsg string) <-chan api.StreamChunk
	sendMessageStreamTo func(ctx context.Context, chatID, userMsg string) <-chan api.StreamChunk

	// Faz 5.1 (yapacam.md) multi-account / role model — see
	// remote_auth_test.go's handler-level tests.
	needsSetup               bool
	installID                string
	createAdminAccount       func(username, password string) (string, error)
	checkSetupCode           func(remoteAddr, code string) error
	bootstrapTokenAuth       func(deviceName string) (string, error)
	sessionRole              func(token string) (string, bool)
	sessionPermissions       func(token string) (config.AccountPermissions, bool)
	listAccounts             func() interface{}
	createAccount            func(username, password, role string, perms config.AccountPermissions) error
	updateAccountPermissions func(id string, perms config.AccountPermissions) error
	deleteAccount            func(id string) error
	changeAccountPassword    func(sessionToken, id, currentPassword, newPassword string) error
	passwordsSet             []string // "id=password" of SetAccountPassword calls
	browseServerPath         func(path string) (interface{}, error)
	getOutboxFile            func(token string) (string, string, bool)

	// Live Mode v2 (see PLAN_live_mode_v2.md) — overridable so
	// handlers_livemode_session_test.go can exercise newLiveModeSession's
	// active-engine dispatch without a real App.
	getLiveModeConfig        func() config.LiveModeConfig
	getLiveModeEngines       func() []livemode.EngineConfig
	newLiveModeSession       func(ctx context.Context) livemode.Session
	listLiveModeEngineModels func(ctx context.Context, t livemode.EngineType, apiKey string) ([]livemode.ModelInfo, error)

	// Dev gateway (/v1/*) auth — see openai_handlers_test.go's non-loopback
	// key-bypass regression coverage.
	devGatewayRequireAPIKey bool
	devGatewayTokenValue    string
}

func (b *swarmStubBridge) GetRemoteAccessToken() string { return b.token }

func (b *swarmStubBridge) HostSwarmCreate(modelPath string) (string, error) {
	if b.hostCreate != nil {
		return b.hostCreate(modelPath)
	}
	return "", nil
}
func (b *swarmStubBridge) HostSwarmAddWorker(id, secret, myRPCAddress, label string) error {
	if b.addWorker != nil {
		return b.addWorker(id, secret, myRPCAddress, label)
	}
	return nil
}
func (b *swarmStubBridge) HostSwarmRemoveWorker(id string) error {
	if b.removeWorker != nil {
		return b.removeWorker(id)
	}
	return nil
}
func (b *swarmStubBridge) HostSwarmReorderWorkers(fromIdx, toIdx int) error {
	if b.reorder != nil {
		return b.reorder(fromIdx, toIdx)
	}
	return nil
}
func (b *swarmStubBridge) HostSwarmSetShare(id string, pct float64) error {
	if b.setShare != nil {
		return b.setShare(id, pct)
	}
	return nil
}
func (b *swarmStubBridge) HostSwarmStart(ctxSize int) error {
	if b.start != nil {
		return b.start(ctxSize)
	}
	return nil
}
func (b *swarmStubBridge) HostSwarmStop() error {
	if b.stop != nil {
		return b.stop()
	}
	return nil
}
func (b *swarmStubBridge) HostSwarmClose() error {
	if b.close != nil {
		return b.close()
	}
	return nil
}
func (b *swarmStubBridge) HostSwarmStatus() interface{} {
	if b.hostStatus != nil {
		return b.hostStatus()
	}
	return map[string]string{"role": "none"}
}
func (b *swarmStubBridge) JoinSwarm(code string) error {
	if b.join != nil {
		return b.join(code)
	}
	return nil
}
func (b *swarmStubBridge) LeaveSwarm() error {
	if b.leave != nil {
		return b.leave()
	}
	return nil
}
func (b *swarmStubBridge) JoinSwarmStatus() interface{} {
	if b.joinStatus != nil {
		return b.joinStatus()
	}
	return map[string]string{"role": "none"}
}
func (b *swarmStubBridge) SwarmStatusSnapshot() interface{} {
	if b.status != nil {
		return b.status()
	}
	return map[string]string{"role": "none"}
}

// ─── FullBridge no-ops (everything not covered above) ───
func (b *swarmStubBridge) SendMessageStream(ctx context.Context, userMsg string) <-chan api.StreamChunk {
	if b.sendMessageStream != nil {
		return b.sendMessageStream(ctx, userMsg)
	}
	ch := make(chan api.StreamChunk)
	close(ch)
	return ch
}
func (b *swarmStubBridge) SendMessageStreamTo(ctx context.Context, chatID, userMsg string) <-chan api.StreamChunk {
	if b.sendMessageStreamTo != nil {
		return b.sendMessageStreamTo(ctx, chatID, userMsg)
	}
	return b.SendMessageStream(ctx, userMsg)
}
func (b *swarmStubBridge) SendMessageWithImageStream(ctx context.Context, userMsg string, imagePath string) <-chan api.StreamChunk {
	return b.SendMessageStream(ctx, userMsg)
}
func (b *swarmStubBridge) SendMessageWithFileStream(ctx context.Context, userMsg string, filePath string) <-chan api.StreamChunk {
	return b.SendMessageStream(ctx, userMsg)
}
func (b *swarmStubBridge) ExportChat() string                                { return "" }
func (b *swarmStubBridge) GenerateChatTitle() string                         { return "" }
func (b *swarmStubBridge) GetSystemPrompt() string                           { return "" }
func (b *swarmStubBridge) SetSystemPrompt(prompt string) error               { return nil }
func (b *swarmStubBridge) ResetSystemPrompt() error                          { return nil }
func (b *swarmStubBridge) GetCodeSubModePrompt(subMode string) string        { return "" }
func (b *swarmStubBridge) SetCodeSubModePrompt(subMode, prompt string) error { return nil }
func (b *swarmStubBridge) ResetCodeSubModePrompt(subMode string) error       { return nil }
func (b *swarmStubBridge) GetIncognitoPrompt() string                        { return "" }
func (b *swarmStubBridge) SetIncognitoPrompt(prompt string) error            { return nil }
func (b *swarmStubBridge) GetUILanguage() string                             { return b.uiLanguage }
func (b *swarmStubBridge) SetUILanguage(lang string) error                   { b.uiLanguage = lang; return nil }
func (b *swarmStubBridge) SetConfigKey(key, value string) (string, error)    { return value, nil }
func (b *swarmStubBridge) GetMinimalMode() bool                              { return false }
func (b *swarmStubBridge) SetMinimalMode(enabled bool) error                 { return nil }
func (b *swarmStubBridge) GetMinimalModeOverrides() (bool, bool, bool, bool) {
	return false, false, false, false
}
func (b *swarmStubBridge) SetMinimalModeOverrides(a, b2, c, d bool) error             { return nil }
func (b *swarmStubBridge) ClearAllMemory() error                                      { return nil }
func (b *swarmStubBridge) ClearChatHistoryMemory() (int, error)                       { return 0, nil }
func (b *swarmStubBridge) ListMemoryFiles() []memory.GobFileInfo                      { return nil }
func (b *swarmStubBridge) DeleteMemoryFile(relPath string) error                      { return nil }
func (b *swarmStubBridge) GetMemorySettings() config.MemoryConfig                     { return config.MemoryConfig{} }
func (b *swarmStubBridge) UpdateMemorySettings(topK int, minSimilarity float32) error { return nil }
func (b *swarmStubBridge) GetWebSearchEnabled() bool                                  { return false }
func (b *swarmStubBridge) GetImageConfig() config.ImageConfig                         { return config.ImageConfig{} }
func (b *swarmStubBridge) SetImageConfig(config.ImageConfig) error                    { return nil }
func (b *swarmStubBridge) UpdateWebSearchConfig(enabled bool) error                   { return nil }
func (b *swarmStubBridge) GetBrowserKeepAlive() bool                                  { return false }
func (b *swarmStubBridge) SetBrowserKeepAlive(keepAlive bool) error                   { return nil }
func (b *swarmStubBridge) GetBrowserInstalled(ctx context.Context) bool               { return false }
func (b *swarmStubBridge) InstallBrowser(ctx context.Context) error                   { return nil }
func (b *swarmStubBridge) GetBrowserInstallProgress() browserengine.InstallProgress {
	return browserengine.InstallProgress{}
}
func (b *swarmStubBridge) NavigateBrowserSession(ctx context.Context, rawURL string) ([]byte, string, error) {
	if b.navigateBrowserSession != nil {
		return b.navigateBrowserSession(ctx, rawURL)
	}
	return nil, "", nil
}
func (b *swarmStubBridge) ClickBrowserSession(ctx context.Context, x, y float64) ([]byte, string, error) {
	if b.clickBrowserSession != nil {
		return b.clickBrowserSession(ctx, x, y)
	}
	return nil, "", nil
}
func (b *swarmStubBridge) ScrollBrowserSession(ctx context.Context, dx, dy int) ([]byte, string, error) {
	if b.scrollBrowserSession != nil {
		return b.scrollBrowserSession(ctx, dx, dy)
	}
	return nil, "", nil
}
func (b *swarmStubBridge) TypeBrowserSession(ctx context.Context, text string, enter bool) ([]byte, string, error) {
	if b.typeBrowserSession != nil {
		return b.typeBrowserSession(ctx, text, enter)
	}
	return nil, "", nil
}
func (b *swarmStubBridge) CloseBrowserSession() error {
	if b.closeBrowserSession != nil {
		return b.closeBrowserSession()
	}
	return nil
}
func (b *swarmStubBridge) BrowserSessionStatus(ctx context.Context) (bool, string) {
	if b.browserSessionStatus != nil {
		return b.browserSessionStatus(ctx)
	}
	return false, ""
}
func (b *swarmStubBridge) GetMemoryEnabled() bool              { return false }
func (b *swarmStubBridge) SetMemoryEnabled(enabled bool) error { return nil }
func (b *swarmStubBridge) SetMemoryDreamSettings(enabled bool, initialDelayMinutes, intervalHours int) error {
	return nil
}
func (b *swarmStubBridge) RunDreamNow(ctx context.Context) (before, after int, ran bool, err error) {
	return 0, 0, false, nil
}
func (b *swarmStubBridge) DebugMemorySearch(query string) []memory.MemoryResult { return nil }
func (b *swarmStubBridge) GetKnownFacts() []memory.MemoryResult                 { return nil }
func (b *swarmStubBridge) DeleteMemoriesByIDs(ids []string) (int, error)        { return 0, nil }
func (b *swarmStubBridge) SetFactLearning(on bool) error                        { return nil }
func (b *swarmStubBridge) UndoLearnedFact(id string) (bool, error)              { return false, nil }
func (b *swarmStubBridge) ForgetChatMemories(chatID string) (int, error)        { return 0, nil }
func (b *swarmStubBridge) RestoreMemories(ids []string) (int, error)            { return 0, nil }
func (b *swarmStubBridge) PurgeDeletedMemories(ids []string) (int, error)       { return 0, nil }
func (b *swarmStubBridge) ListMemoryTidyRuns() ([]memory.TidyRun, error)        { return nil, nil }
func (b *swarmStubBridge) UndoMemoryTidyRun(id string) (int, error)             { return 0, nil }
func (b *swarmStubBridge) CountChatMemories(chatID string) (facts, messages int, err error) {
	return 0, 0, nil
}
func (b *swarmStubBridge) ListLearnedFacts(limit int) ([]memory.MemoryResult, error) {
	return nil, nil
}
func (b *swarmStubBridge) SaveExplicitMemoryInChat(chatID, content, tags string) (string, error) {
	return "", nil
}
func (b *swarmStubBridge) SearchMemoriesToForget(chatID, words string, chats bool, limit int) ([]memory.MemoryResult, int, error) {
	return nil, 0, nil
}
func (b *swarmStubBridge) ListDeletedMemories(limit, offset int) ([]memory.DeletedMemory, int, error) {
	return nil, 0, nil
}
func (b *swarmStubBridge) ListConversationMemories(limit, offset int) ([]memory.MemoryResult, int, error) {
	return nil, 0, nil
}
func (b *swarmStubBridge) UpdatePinnedFact(oldID, content, tags string) error { return nil }
func (b *swarmStubBridge) SaveExplicitMemory(content, tags string) error      { return nil }
func (b *swarmStubBridge) DeleteExplicitMemory(pattern string) (int, error)   { return 0, nil }
func (b *swarmStubBridge) ImportMemoryFromText(ctx context.Context, rawText string) (int, bool, error) {
	return 0, false, nil
}
func (b *swarmStubBridge) GenerateSelfInsight(ctx context.Context, windowDays int, lang string) (string, error) {
	return "", nil
}
func (b *swarmStubBridge) SynthesizeSpeech(text string) ([]byte, error) {
	if b.synthesize != nil {
		return b.synthesize(text)
	}
	return nil, nil
}
func (b *swarmStubBridge) GetTTSFillerSound() ([]byte, error)   { return nil, nil }
func (b *swarmStubBridge) GetWhisperEnabled() bool              { return false }
func (b *swarmStubBridge) SetWhisperEnabled(enabled bool) error { return nil }
func (b *swarmStubBridge) ExportMemories() ([]byte, error)      { return nil, nil }
func (b *swarmStubBridge) ImportMemories(data []byte) (memory.ImportResult, error) {
	return memory.ImportResult{}, nil
}
func (b *swarmStubBridge) GetMemoryStats() models.MemoryStats { return models.MemoryStats{} }
func (b *swarmStubBridge) VoiceInputStatus() models.VoiceInputStatus {
	return models.VoiceInputStatus{State: models.VoiceDownloading, Percent: 40}
}
func (b *swarmStubBridge) FilteredMemorySearch(query string, topK int, since string, tag string) []memory.MemoryResult {
	return nil
}
func (b *swarmStubBridge) GetUsageStats(days int) stats.Summary { return stats.Summary{} }
func (b *swarmStubBridge) GetImageBase64(path string) string    { return "" }
func (b *swarmStubBridge) GetVersion() string                   { return "test" }
func (b *swarmStubBridge) CheckLatestVersion() (string, error)  { return "", nil }
func (b *swarmStubBridge) CheckForUpdate(context.Context, bool) (*updater.Info, error) {
	return &updater.Info{}, nil
}
func (b *swarmStubBridge) ApplyUpdate(string, string) error                            { return nil }
func (b *swarmStubBridge) UpdateStatus() updater.Status                                { return updater.Status{} }
func (b *swarmStubBridge) ListChats() []sessions.SessionInfo                           { return nil }
func (b *swarmStubBridge) NewAgentChat(projectPath string) string                      { return "" }
func (b *swarmStubBridge) GetAgentEnabled() bool                                       { return false }
func (b *swarmStubBridge) SetAgentEnabled(enabled bool) error                          { return nil }
func (b *swarmStubBridge) HandleAgentPermission(requestID string, policy string) error { return nil }
func (b *swarmStubBridge) GetAgentPermissions() []agent.PermissionRecord               { return nil }
func (b *swarmStubBridge) RevokeAgentPermission(id string) error                       { return nil }
func (b *swarmStubBridge) ClearAgentPermissions()                                      {}
func (b *swarmStubBridge) AnswerAgentPermission(requestID, policy, reason string) error {
	return nil
}
func (b *swarmStubBridge) AgentPermissionSeen(requestID string, visible bool) (int, error) {
	return 60, nil
}
func (b *swarmStubBridge) PeekAgentUndo(chatID string) (agent.UndoInfo, error) {
	return agent.UndoInfo{}, agent.ErrNothingToUndo
}
func (b *swarmStubBridge) UndoAgentEdit(chatID, id string, keepBoth bool) (agent.UndoInfo, error) {
	return agent.UndoInfo{}, agent.ErrNothingToUndo
}
func (b *swarmStubBridge) AgentTurnChanges(chatID, turnID string) ([]agent.FileDiff, error) {
	return nil, agent.ErrNothingToUndo
}
func (b *swarmStubBridge) UndoAgentTurn(chatID, turnID, name string) (agent.TurnUndo, error) {
	return agent.TurnUndo{}, agent.ErrNothingToUndo
}
func (b *swarmStubBridge) SetAgentAutoPermission(enabled bool) error { return nil }
func (b *swarmStubBridge) GetAgentAutoPermission() bool              { return false }
func (b *swarmStubBridge) SearchModels(query string) ([]modelstore.HFModelResult, error) {
	return nil, nil
}
func (b *swarmStubBridge) GetModelFiles(repoID string) ([]modelstore.GGUFFile, error) {
	return nil, b.modelFilesErr
}
func (b *swarmStubBridge) DownloadModel(repoID, filename string, expectedSize int64) error {
	return nil
}
func (b *swarmStubBridge) GetDownloadProgress() []*modelstore.DownloadProgress { return nil }
func (b *swarmStubBridge) CancelDownload(repoID, filename string)              {}
func (b *swarmStubBridge) ImportLocalModel(sourcePath string) error            { return nil }
func (b *swarmStubBridge) ListLocalModels() []modelstore.LocalModel            { return nil }
func (b *swarmStubBridge) DeleteLocalModel(path string) error                  { return nil }
func (b *swarmStubBridge) StartLocalModel(modelPath string, ctxSize, port, gpuLayers int) error {
	return nil
}
func (b *swarmStubBridge) StopLocalModel() error                                     { return nil }
func (b *swarmStubBridge) GetLocalModelStatus() llama.ServerStatus                   { return llama.ServerStatus{} }
func (b *swarmStubBridge) StartEmbeddingModel(modelPath string, gpuLayers int) error { return nil }
func (b *swarmStubBridge) StopEmbeddingModel() error                                 { return nil }
func (b *swarmStubBridge) GetEmbeddingModelStatus() llama.ServerStatus               { return llama.ServerStatus{} }
func (b *swarmStubBridge) DetectGPU() llama.GPUInfo                                  { return llama.GPUInfo{} }
func (b *swarmStubBridge) CheckLlamaInstallation() bool                              { return false }
func (b *swarmStubBridge) InstallLlamaServer() error                                 { return nil }
func (b *swarmStubBridge) LlamaInstallStatus() llama.InstallStatus                   { return llama.InstallStatus{} }
func (b *swarmStubBridge) SkipLlamaGPUInstall() error                                { return nil }
func (b *swarmStubBridge) GetLlamaConfig() config.LlamaConfig                        { return config.LlamaConfig{} }
func (b *swarmStubBridge) UpdateLlamaConfig(cfg config.LlamaConfigUpdate) error      { return nil }
func (b *swarmStubBridge) GetCLIStatus(cliType string) interface{}                   { return nil }
func (b *swarmStubBridge) SetChatCLIProvider(chatID, cliType string) error           { return nil }
func (b *swarmStubBridge) GetChatCLIProvider(chatID string) string                   { return "" }
func (b *swarmStubBridge) SetChatCLIWorkdir(chatID, dir string) error                { return nil }
func (b *swarmStubBridge) GetChatCLIWorkdir(chatID string) string                    { return "" }
func (b *swarmStubBridge) SendCLIMessageStream(ctx context.Context, chatID, userMsg string) <-chan api.StreamChunk {
	ch := make(chan api.StreamChunk)
	close(ch)
	return ch
}
func (b *swarmStubBridge) GetRunningCLIChats() []string  { return nil }
func (b *swarmStubBridge) GetStreamingChatIDs() []string { return nil }
func (b *swarmStubBridge) FriendlyError(raw string) string {
	if b.friendly != nil {
		return b.friendly(raw)
	}
	return raw
}
func (b *swarmStubBridge) ContextReport(chatID string) models.ContextReport {
	return models.ContextReport{Window: 1000, Used: 250, Percent: 25, Categories: []models.ContextCategory{{Key: "messages", Tokens: 250}}, Limits: []models.QuotaMeter{}}
}
func (b *swarmStubBridge) ListProjectFiles(root, query string) []string                 { return nil }
func (b *swarmStubBridge) ListCLICommands(cliType, chatID string) []agentcli.Command    { return nil }
func (b *swarmStubBridge) SetChatCLIModel(chatID, model string) error                   { return nil }
func (b *swarmStubBridge) GetChatCLIModel(chatID string) string                         { return "" }
func (b *swarmStubBridge) ListCLIModels(cliType string) []string                        { return nil }
func (b *swarmStubBridge) GetChatCodeMode(chatID string) (bool, bool)                   { return false, false }
func (b *swarmStubBridge) SetChatCodeMode(chatID string, enabled *bool) error           { return nil }
func (b *swarmStubBridge) GetChatCodeSubMode(chatID string) (string, bool)              { return "auto", false }
func (b *swarmStubBridge) SetChatCodeSubMode(chatID string, subMode *string) error      { return nil }
func (b *swarmStubBridge) GetRemoteAccessStatus() interface{}                           { return nil }
func (b *swarmStubBridge) SetRemoteAccess(enabled bool, port int) error                 { return nil }
func (b *swarmStubBridge) SetNgrokMode(enabled bool, port int, ngrokToken string) error { return nil }
func (b *swarmStubBridge) SetTailscaleMode(enabled bool, authKey, hostname string, funnel bool, port int) error {
	return nil
}
func (b *swarmStubBridge) SetBeta(enabled bool) error                                { return nil }
func (b *swarmStubBridge) SetNgrokAutoStart(autoStart bool)                          {}
func (b *swarmStubBridge) GetListenAddr() string                                     { return "127.0.0.1" }
func (b *swarmStubBridge) SetListenAddr(addr string)                                 {}
func (b *swarmStubBridge) GetRemoteAuthMode() string                                 { return b.configuredAuthMode() }
func (b *swarmStubBridge) SetRemoteAuthConfig(mode, username, password string) error { return nil }
func (b *swarmStubBridge) VerifyRemoteDeviceToken(token string) bool {
	return token != "" && token == b.token
}
func (b *swarmStubBridge) ValidateRemoteSession(token string) bool { return false }
func (b *swarmStubBridge) LoginRemotePassword(remoteAddr, username, password string, remember bool) (string, string, error) {
	return "", "", nil
}
func (b *swarmStubBridge) ListRemoteDevices() interface{}                 { return nil }
func (b *swarmStubBridge) CreateRemoteDevice(name string) (string, error) { return "", nil }
func (b *swarmStubBridge) RevokeRemoteDevice(id string) error             { return nil }
func (b *swarmStubBridge) GetOnboardingComplete() bool                    { return false }
func (b *swarmStubBridge) SetOnboardingComplete(completed bool) error     { return nil }
func (b *swarmStubBridge) GetOnboardingState() (bool, bool, bool)         { return false, false, false }
func (b *swarmStubBridge) SetOnboardingState(completed, tourSeen, launchpadSeen *bool) error {
	return nil
}
func (b *swarmStubBridge) NeedsSetup() bool                               { return b.needsSetup }
func (b *swarmStubBridge) DeclineSetup() error                            { b.needsSetup = false; return nil }
func (b *swarmStubBridge) InstallID() string                              { return b.installID }
func (b *swarmStubBridge) CheckSetupCode(remoteAddr, code string) error {
	if b.checkSetupCode != nil {
		return b.checkSetupCode(remoteAddr, code)
	}
	return nil
}
func (b *swarmStubBridge) CreateAdminAccount(username, password string) (string, error) {
	if b.createAdminAccount != nil {
		return b.createAdminAccount(username, password)
	}
	return "", nil
}
func (b *swarmStubBridge) BootstrapTokenAuth(deviceName string) (string, error) {
	if b.bootstrapTokenAuth != nil {
		return b.bootstrapTokenAuth(deviceName)
	}
	return "", nil
}
func (b *swarmStubBridge) SessionRole(token string) (string, bool) {
	if b.sessionRole != nil {
		return b.sessionRole(token)
	}
	return "", false
}
func (b *swarmStubBridge) SessionPermissions(token string) (config.AccountPermissions, bool) {
	if b.sessionPermissions != nil {
		return b.sessionPermissions(token)
	}
	return config.AccountPermissions{}, false
}
func (b *swarmStubBridge) ListAccounts() interface{} {
	if b.listAccounts != nil {
		return b.listAccounts()
	}
	return nil
}
func (b *swarmStubBridge) CreateAccount(username, password, role string, perms config.AccountPermissions) error {
	if b.createAccount != nil {
		return b.createAccount(username, password, role, perms)
	}
	return nil
}
func (b *swarmStubBridge) UpdateAccountPermissions(id string, perms config.AccountPermissions) error {
	if b.updateAccountPermissions != nil {
		return b.updateAccountPermissions(id, perms)
	}
	return nil
}
func (b *swarmStubBridge) DeleteAccount(id string) error {
	if b.deleteAccount != nil {
		return b.deleteAccount(id)
	}
	return nil
}
func (b *swarmStubBridge) ChangeAccountPassword(sessionToken, id, currentPassword, newPassword string) error {
	if b.changeAccountPassword != nil {
		return b.changeAccountPassword(sessionToken, id, currentPassword, newPassword)
	}
	return nil
}
func (b *swarmStubBridge) BrowseServerPath(path string) (interface{}, error) {
	if b.browseServerPath != nil {
		return b.browseServerPath(path)
	}
	return nil, nil
}
func (b *swarmStubBridge) MakeServerDirectory(parent, name string) (interface{}, error) {
	return nil, nil
}
func (b *swarmStubBridge) GetOutboxFile(token string) (string, string, bool) {
	if b.getOutboxFile != nil {
		return b.getOutboxFile(token)
	}
	return "", "", false
}
func (b *swarmStubBridge) GetDevGatewayConfig() (bool, bool, string) {
	return b.devGatewayRequireAPIKey, false, ""
}
func (b *swarmStubBridge) SetDevGatewayConfig(requireAPIKey, useMemory bool, systemPrompt string) error {
	return nil
}
func (b *swarmStubBridge) GetDevGatewayToken() string               { return b.devGatewayTokenValue }
func (b *swarmStubBridge) RotateDevGatewayToken() string            { return "" }
func (b *swarmStubBridge) ListGatewayModels() []models.GatewayModel { return nil }
func (b *swarmStubBridge) DevGatewayChatStream(ctx context.Context, modelSpec string, req provider.ChatRequest) (<-chan provider.StreamChunk, string, error) {
	ch := make(chan provider.StreamChunk)
	close(ch)
	return ch, "", nil
}
func (b *swarmStubBridge) DevGatewayChat(ctx context.Context, modelSpec string, req provider.ChatRequest) (*provider.ChatResponse, string, error) {
	return nil, "", nil
}
func (b *swarmStubBridge) RecordGatewayLog(modelSpec string, stream, hasTools bool, requestText, responseText, errMsg string, duration time.Duration) {
}
func (b *swarmStubBridge) GetGatewayLogs() []models.GatewayLogEntry         { return nil }
func (b *swarmStubBridge) MaybeSaveGatewayMemory(userMsg, reply string)     {}
func (b *swarmStubBridge) GetClaudeCodeCLIConnected() bool                  { return false }
func (b *swarmStubBridge) GetClaudeCodeCLIModel() string                    { return "" }
func (b *swarmStubBridge) ConnectClaudeCodeCLI(baseURL, model string) error { return nil }
func (b *swarmStubBridge) DisconnectClaudeCodeCLI() error                   { return nil }
func (b *swarmStubBridge) SubscriptionsState(ctx context.Context) models.SubscriptionsState {
	return models.SubscriptionsState{}
}
func (b *swarmStubBridge) QuotaSignalForError(errText string) *models.QuotaSignal {
	if b.quotaForError != nil {
		return b.quotaForError(errText)
	}
	return nil
}
func (b *swarmStubBridge) QuotaLowSignal() *models.QuotaSignal {
	if b.quotaLow != nil {
		return b.quotaLow()
	}
	return nil
}
func (b *swarmStubBridge) WarmQuota()                                             { b.warmed++ }
func (b *swarmStubBridge) StartSubscriptionLogin(provider string) (string, error) { return "", nil }
func (b *swarmStubBridge) CancelSubscriptionLogin()                               {}
func (b *swarmStubBridge) SubmitSubscriptionCallback(callbackURL string) error    { return nil }
func (b *swarmStubBridge) LogoutSubscription(provider string) error { return nil }
func (b *swarmStubBridge) RecheckSubscription(ctx context.Context, provider string) error {
	return nil
}
func (b *swarmStubBridge) SetProviderModel(name, model string) error              { return nil }
func (b *swarmStubBridge) ListProviderModels(ctx context.Context, name string) ([]models.ProviderModel, string, error) {
	return nil, "", nil
}
func (b *swarmStubBridge) GetProviders() []provider.ProviderConfig                       { return nil }
func (b *swarmStubBridge) UpdateProvider(cfg provider.ProviderConfig) error              { return nil }
func (b *swarmStubBridge) DeleteProvider(pt provider.ProviderType, name ...string) error { return nil }
func (b *swarmStubBridge) TestProviderConnection(cfg provider.ProviderConfig) error      { return nil }
func (b *swarmStubBridge) SetActiveProvider(name string)                                 {}
func (b *swarmStubBridge) GetActiveProvider() string                                     { return "" }
func (b *swarmStubBridge) GetTTSProviders() []tts.ProviderConfig                         { return nil }
func (b *swarmStubBridge) UpdateTTSProvider(cfg tts.ProviderConfig) error                { return nil }
func (b *swarmStubBridge) DeleteTTSProvider(pt tts.ProviderType, name ...string) error   { return nil }
func (b *swarmStubBridge) TestTTSProviderConnection(cfg tts.ProviderConfig) error        { return nil }
func (b *swarmStubBridge) GetTTSVoiceCatalog() []tts.Voice                               { return nil }
func (b *swarmStubBridge) GetSelectedTTSVoicePath() string                               { return "" }
func (b *swarmStubBridge) GetLocalTTSVoices() []tts.LocalVoice                           { return nil }
func (b *swarmStubBridge) GetTTSVoiceDownloadProgress() []*tts.VoiceDownloadProgress     { return nil }
func (b *swarmStubBridge) DownloadTTSVoice(locale, name, quality string) error           { return nil }
func (b *swarmStubBridge) DeleteTTSVoice(id string) error                                { return nil }
func (b *swarmStubBridge) SelectTTSVoice(id string) error                                { return nil }
func (b *swarmStubBridge) ListTTSProviderModels(ctx context.Context, pt tts.ProviderType, apiKey string) ([]tts.ElevenLabsModel, error) {
	return nil, nil
}
func (b *swarmStubBridge) ListTTSProviderVoices(ctx context.Context, pt tts.ProviderType, apiKey string) ([]tts.ElevenLabsVoice, error) {
	return nil, nil
}
func (b *swarmStubBridge) GetSTTProviders() []stt.ProviderConfig                       { return nil }
func (b *swarmStubBridge) UpdateSTTProvider(cfg stt.ProviderConfig) error              { return nil }
func (b *swarmStubBridge) DeleteSTTProvider(pt stt.ProviderType, name ...string) error { return nil }
func (b *swarmStubBridge) GetLiveModeConfig() config.LiveModeConfig {
	if b.getLiveModeConfig != nil {
		return b.getLiveModeConfig()
	}
	return config.LiveModeConfig{}
}
func (b *swarmStubBridge) UpdateLiveModeConfig(cfg config.LiveModeConfig) error { return nil }
func (b *swarmStubBridge) GetLiveModeEngines() []livemode.EngineConfig {
	if b.getLiveModeEngines != nil {
		return b.getLiveModeEngines()
	}
	return nil
}
func (b *swarmStubBridge) UpdateLiveModeEngine(cfg livemode.EngineConfig) error { return nil }
func (b *swarmStubBridge) DeleteLiveModeEngine(t livemode.EngineType) error     { return nil }
func (b *swarmStubBridge) ListLiveModeEngineModels(ctx context.Context, t livemode.EngineType, apiKey string) ([]livemode.ModelInfo, error) {
	if b.listLiveModeEngineModels != nil {
		return b.listLiveModeEngineModels(ctx, t, apiKey)
	}
	return nil, nil
}
func (b *swarmStubBridge) NewLiveModeSession(ctx context.Context) livemode.Session {
	if b.newLiveModeSession != nil {
		return b.newLiveModeSession(ctx)
	}
	return livemode.NewEchoSession()
}
func (b *swarmStubBridge) GetOrchestraConfig() orchestra.OrchestraConfig {
	return orchestra.OrchestraConfig{}
}
func (b *swarmStubBridge) UpdateOrchestraConfig(cfg orchestra.OrchestraConfig) error { return nil }
func (b *swarmStubBridge) GetProactiveSettings() config.ProactiveConfig {
	return config.ProactiveConfig{}
}
func (b *swarmStubBridge) SetProactiveSettings(enabled bool, level string) error { return nil }
func (b *swarmStubBridge) GetPendingSuggestion() *proactive.PendingSuggestion    { return nil }
func (b *swarmStubBridge) RespondToSuggestion(id, response string) (bool, error) { return false, nil }
func (b *swarmStubBridge) ListLearnedPatterns() []observer.TimePattern           { return nil }
func (b *swarmStubBridge) ForgetPattern(id string) error                         { return nil }
func (b *swarmStubBridge) ClearLearningData() error                              { return nil }
func (b *swarmStubBridge) GetEvents() []map[string]string                        { return nil }
func (b *swarmStubBridge) CheckAuth() bool                                       { return false }
func (b *swarmStubBridge) StartSyncAuth() (string, error)                        { return "", nil }
func (b *swarmStubBridge) GetSyncAccount() interface{}                           { return nil }
func (b *swarmStubBridge) GetSyncSettings() interface{}                          { return nil }
func (b *swarmStubBridge) UpdateSyncSettings(enabled bool, clientID, clientSecret, passphrase, tokenPath string, intervalMessages int) error {
	return nil
}
func (b *swarmStubBridge) TriggerSync() error                      { return b.syncErr }
func (b *swarmStubBridge) PullSync(withoutCopy bool) error         { return b.syncErr }
func (b *swarmStubBridge) SyncNow()                                {}
func (b *swarmStubBridge) SyncStatus() models.SyncStatus           { return b.syncStatus }
func (b *swarmStubBridge) DisconnectSync() error                   { return nil }
func (b *swarmStubBridge) StartWhatsApp(ctx context.Context) error { return nil }
func (b *swarmStubBridge) StopWhatsApp()                           {}
func (b *swarmStubBridge) LogoutWhatsApp() error                   { return nil }
func (b *swarmStubBridge) WhatsAppStatus() map[string]interface{}  { return map[string]interface{}{} }
func (b *swarmStubBridge) WhatsAppSend(ctx context.Context, jid, text string) (string, error) {
	return "", nil
}
func (b *swarmStubBridge) WhatsAppSearch(query string, limit int) ([]whatsapp.Message, error) {
	return nil, nil
}
func (b *swarmStubBridge) WhatsAppGetChats() ([]whatsapp.ChatSummary, error) { return nil, nil }
func (b *swarmStubBridge) WhatsAppGetMessages(chatJID string, limit int) ([]whatsapp.Message, error) {
	return nil, nil
}
func (b *swarmStubBridge) WhatsAppAvatar(jid string, full bool) ([]byte, error) { return nil, nil }
func (b *swarmStubBridge) WhatsAppStats() (int, int, error)                     { return 0, 0, nil }
func (b *swarmStubBridge) GetWhatsAppChatMode() bool                            { return false }
func (b *swarmStubBridge) SetWhatsAppChatMode(enabled bool)                     {}
func (b *swarmStubBridge) WhatsAppChatStream(ctx context.Context, userMsg string) <-chan api.StreamChunk {
	return b.SendMessageStream(ctx, userMsg)
}
func (b *swarmStubBridge) TelegramPairingCode() (string, time.Time, error) {
	return "123456", time.Now().Add(time.Minute), nil
}
func (b *swarmStubBridge) GetWhatsAppSelfChatAssistant() bool                       { return false }
func (b *swarmStubBridge) SetWhatsAppSelfChatAssistant(enabled bool) error          { return nil }
func (b *swarmStubBridge) StartTelegram(ctx context.Context, botToken string) error { return nil }
func (b *swarmStubBridge) ReconnectTelegram(ctx context.Context) error              { return nil }
func (b *swarmStubBridge) StopTelegram()                                            {}
func (b *swarmStubBridge) DisconnectTelegram() error                                { return nil }
func (b *swarmStubBridge) UnlinkTelegramOwner() error                               { return nil }
func (b *swarmStubBridge) GetTelegramStatus() map[string]interface{}                { return map[string]interface{}{} }
func (b *swarmStubBridge) ExportData(includeModels bool) ([]byte, error)            { return nil, nil }
func (b *swarmStubBridge) ImportData(data []byte) error                             { return nil }
func (b *swarmStubBridge) WipeAllData() error                                       { return nil }
func (b *swarmStubBridge) RemoveCLI() error                                         { return nil }
func (b *swarmStubBridge) ReinstallCLI() error                                      { return nil }
func (b *swarmStubBridge) UninstallMemo(keepMemory bool) (string, error)            { return "", nil }
func (b *swarmStubBridge) ListSkills() []skill.SkillDefinition                      { return nil }
func (b *swarmStubBridge) InstallSkill(path string) (*skill.SkillDefinition, error) { return nil, nil }
func (b *swarmStubBridge) RemoveSkill(name string) error                            { return nil }
func (b *swarmStubBridge) GetSkill(name string) (*skill.SkillDefinition, error)     { return nil, nil }
func (b *swarmStubBridge) SetChatActiveSkills(chatID string, names []string) error  { return nil }
func (b *swarmStubBridge) GetChatActiveSkills(chatID string) []string               { return nil }
func (b *swarmStubBridge) Shutdown(ctx context.Context)                             {}
func (b *swarmStubBridge) CreateTaskList(chatID, title string, items []string) (*taskloop.TaskList, error) {
	return nil, nil
}
func (b *swarmStubBridge) CreateTaskListFromTaskMd(chatID, title, taskMdPath string) (*taskloop.TaskList, error) {
	return nil, nil
}
func (b *swarmStubBridge) CancelTaskList(listID string) error  { return nil }
func (b *swarmStubBridge) SkipCurrentItem(listID string) error { return nil }
func (b *swarmStubBridge) RetryTaskList(ctx context.Context, listID string) error {
	if b.retryTask != nil {
		return b.retryTask(listID)
	}
	return nil
}
func (b *swarmStubBridge) InjectTaskMessage(ctx context.Context, listID, text string) (string, error) {
	if b.injectTask != nil {
		return b.injectTask(listID, text)
	}
	return "", nil
}
func (b *swarmStubBridge) ListRunningTasks() []taskloop.RunningTaskInfo {
	if b.listRunningTasks != nil {
		return b.listRunningTasks()
	}
	return nil
}
func (b *swarmStubBridge) GetActivityStatus() models.ActivityStatus {
	if b.getActivityStatus != nil {
		return b.getActivityStatus()
	}
	return models.ActivityStatus{State: models.ActivityIdle}
}
func (b *swarmStubBridge) SubscribeTaskEvents() (<-chan string, func()) {
	ch := make(chan string)
	return ch, func() {}
}
func (b *swarmStubBridge) RunningTaskEventSnapshot() []string                     { return nil }
func (b *swarmStubBridge) AddTaskResumeNote(listID, note string) error            { return nil }
func (b *swarmStubBridge) SetTaskListMode(listID, mode string) error              { return nil }
func (b *swarmStubBridge) ApproveTaskPlan(listID string) error                    { return nil }
func (b *swarmStubBridge) GetTaskPlanMd(listID string) (string, error)            { return "", nil }
func (b *swarmStubBridge) SaveTaskPlanMd(listID, md string) error                 { return nil }
func (b *swarmStubBridge) GetTaskLoopSettings() config.TaskLoopConfig             { return config.TaskLoopConfig{} }
func (b *swarmStubBridge) UpdateTaskLoopSettings(config.TaskLoopConfig) error     { return nil }
func (b *swarmStubBridge) GetTaskList(id string) (*taskloop.TaskList, error)      { return nil, nil }
func (b *swarmStubBridge) ListTaskLists() []taskloop.TaskListInfo                 { return nil }
func (b *swarmStubBridge) DeleteTaskList(id string) error                         { return nil }
func (b *swarmStubBridge) StartTaskList(ctx context.Context, listID string) error { return nil }
func (b *swarmStubBridge) StopTaskList(listID string)                             {}
func (b *swarmStubBridge) MailListAccounts() []mail.Account                       { return nil }
func (b *swarmStubBridge) MailRemoveAccount(accountID string) error               { return nil }
func (b *swarmStubBridge) MailAutodiscover(ctx context.Context, emailAddr string) mail.ServerConfig {
	return mail.ServerConfig{}
}
func (b *swarmStubBridge) MailStartOAuth(ctx context.Context, provider, emailAddr string) (mail.OAuthSession, error) {
	return mail.OAuthSession{}, nil
}
func (b *swarmStubBridge) MailGetOAuthStatus(state string) (mail.OAuthSession, bool) {
	return mail.OAuthSession{}, false
}
func (b *swarmStubBridge) MailCompleteManualOAuth(ctx context.Context, state, callbackURL, emailAddr string) (*mail.Account, error) {
	return nil, nil
}
func (b *swarmStubBridge) MailConnectPassword(ctx context.Context, emailAddr, password, displayName, imapHost string, imapPort int, smtpHost string, smtpPort int) (*mail.Account, error) {
	return nil, nil
}
func (b *swarmStubBridge) MailFetchInbox(ctx context.Context, accountID string, limit int) (int, []mail.MessageSummary, error) {
	return 0, nil, nil
}
func (b *swarmStubBridge) MailFetchMessage(ctx context.Context, accountID string, seqNum uint32) (*mail.MessageDetail, error) {
	return nil, nil
}
func (b *swarmStubBridge) MailFetchAttachment(ctx context.Context, accountID string, seqNum uint32, partOrName string) (*mail.AttachmentInfo, error) {
	return nil, nil
}
func (b *swarmStubBridge) MailSearch(ctx context.Context, accountID, query string, limit int) ([]mail.MessageSummary, error) {
	return nil, nil
}
func (b *swarmStubBridge) MailSend(ctx context.Context, req mail.SendRequest) error { return nil }
func (b *swarmStubBridge) MailSaveDraft(ctx context.Context, req mail.SendRequest) (string, error) {
	return "", nil
}
func (b *swarmStubBridge) MailSyncNow(ctx context.Context) error          { return nil }
func (b *swarmStubBridge) MailGetWatcherStats() mail.WatcherStats         { return mail.WatcherStats{} }
func (b *swarmStubBridge) GetMailConfig() config.MailConfig               { return config.MailConfig{} }
func (b *swarmStubBridge) UpdateMailConfig(cfg config.MailConfig) error   { return nil }

// TunnelUp is the optional method viaMemoTunnel looks for.
func (b *swarmStubBridge) TunnelUp() bool { return b.tunnelUp }

func (b *swarmStubBridge) configuredAuthMode() string {
	if b.authMode != "" {
		return b.authMode
	}
	return "token"
}

func (b *swarmStubBridge) RestoreBackup(data []byte, password string, withoutCopy bool) error {
	if withoutCopy {
		return nil
	}
	return b.restoreErr
}

func (b *swarmStubBridge) ListBackupCopies() []models.BackupCopy { return b.backupCopies }
func (b *swarmStubBridge) GetAutoBackup() models.AutoBackupStatus {
	return models.AutoBackupStatus{Enabled: !b.autoBackupOff}
}
func (b *swarmStubBridge) SetAutoBackup(enabled bool) error { b.autoBackupOff = !enabled; return nil }

func (b *swarmStubBridge) RestoreBackupCopy(name string, withoutCopy bool) error {
	b.restoredCopy = name
	return b.restoreErr
}

func (b *swarmStubBridge) SetAccountPassword(id, newPassword string) error {
	b.passwordsSet = append(b.passwordsSet, id+"="+newPassword)
	return nil
}
