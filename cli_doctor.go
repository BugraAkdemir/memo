package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"memo/internal/bysystem"
	"memo/internal/config"
	"memo/internal/fileutil"
	"memo/internal/replcli"
)

// checkState is how one line of memo doctor came out.
type checkState int

const (
	checkOK checkState = iota
	checkWarn
	checkProblem
)

// doctorCheck is one line of memo doctor: what was looked at, how it is, and
// for everything that is not fine what to do about it.
type doctorCheck struct {
	name   string
	state  checkState
	text   string
	advice string
}

// doctorEnv is what memo doctor reads from the computer itself rather than
// from the backend, so that a test can stand in for it.
type doctorEnv struct {
	port     int
	cfg      *config.AppConfig
	cfgErr   error
	free     func(dir string) (uint64, error)
	portBusy func(port int) bool
}

// runDoctorCommand implements `memo doctor`: one screen that says whether
// everything Memo needs is there. It starts and changes nothing. The exit code
// is 1 when something keeps Memo from answering.
func runDoctorCommand(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	port := fs.Int("port", bysystem.Port(), "Backend port")
	token := fs.String("token", "", tokenFlagHelp)
	lang := fs.String("lang", "", "tr | en")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	silenceLogs()
	if *lang != "" && !replcli.SetLanguageOverride(*lang) {
		fmt.Fprintf(os.Stderr, "Bilinmeyen dil / unknown language: %s (tr, en)\n", *lang)
		return 2
	}
	chooseLanguage()

	client := replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", *port))
	if *token != "" {
		client.SetToken(*token)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	cfg, cfgErr := readConfigOnly(config.ConfigFilePath())
	return printDoctor(os.Stdout, runDoctorChecks(ctx, client, doctorEnv{
		port: *port, cfg: cfg, cfgErr: cfgErr, free: fileutil.FreeBytes, portBusy: portInUse,
	}))
}

// readConfigOnly reads the settings without config.Load's side effects (it
// creates and repairs the file). No file yet means the defaults.
func readConfigOnly(path string) (*config.AppConfig, error) {
	cfg := config.Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return config.Default(), err
	}
	return cfg, nil
}

func runDoctorChecks(ctx context.Context, c *replcli.Client, env doctorEnv) []doctorCheck {
	say := replcli.Pick
	checks := []doctorCheck{checkSettingsFile(env)}

	statusCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	statusErr := c.Status(statusCtx)
	cancel()
	if statusErr != nil {
		backend := doctorCheck{name: say("Arka uç", "Backend"), state: checkProblem}
		switch {
		case !isNotRunning(statusErr):
			backend.text = fmt.Sprintf(say("%d portundaki program Memo gibi cevap vermiyor: %v", "The program on port %d does not answer like Memo: %v"), env.port, statusErr)
			backend.advice = say("memo kill ile takılı kalmış bir Memo'yu kapat, ya da Memo'yu --port ile başka bir portta başlat.", "Close a stuck Memo with memo kill, or start Memo on another port with --port.")
		default:
			backend.text = fmt.Sprintf(say("%d portunda çalışmıyor", "Not running on port %d"), env.port)
			backend.advice = say("Başlat: memo (sohbet) ya da memo service restart (sunucu). Diğer satırların çoğu ancak Memo açıkken bakılabilir.", "Start it: memo (a chat) or memo service restart (a server). Most other lines can only be checked while Memo runs.")
		}
		return append(checks, backend, checkDisk(env), checkPorts(env, 0, 0))
	}

	backend := doctorCheck{name: say("Arka uç", "Backend"), text: fmt.Sprintf(say("%d portunda çalışıyor", "Running on port %d"), env.port)}
	if v, err := c.Version(ctx); err == nil && strings.TrimSpace(v) != "" {
		backend.text += ", " + strings.TrimSpace(v)
	}
	updateCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if latest, err := c.CheckVersionUpdate(updateCtx); err == nil && latest != "" {
		backend.state = checkWarn
		backend.text += fmt.Sprintf(say(" (yeni sürüm var: %s)", " (a new version is out: %s)"), latest)
		backend.advice = "memo update"
	}
	cancel()

	active, _ := c.ActiveProviderName(ctx)
	chat, _ := c.ModelStatus(ctx)
	embedding, _ := c.EmbeddingStatus(ctx)
	return append(checks, backend,
		checkEngine(ctx, c, active != ""),
		checkModels(ctx, c, active, chat),
		checkProvider(ctx, c, active),
		checkMemory(ctx, c, embedding),
		checkDisk(env),
		checkPorts(env, runningPort(chat), runningPort(embedding)),
	)
}

func runningPort(st replcli.ModelStatus) int {
	if !st.Running {
		return 0
	}
	return st.Port
}

func checkSettingsFile(env doctorEnv) doctorCheck {
	say := replcli.Pick
	if env.cfgErr != nil {
		return doctorCheck{
			name: say("Ayarlar", "Settings"), state: checkProblem,
			text:   fmt.Sprintf(say("Ayar dosyası okunamıyor: %v", "The settings file cannot be read: %v"), env.cfgErr),
			advice: fmt.Sprintf(say("Dosyayı düzelt ya da adını değiştir, Memo yenisini oluşturur: %s", "Correct the file or rename it and Memo makes a new one: %s"), config.ConfigFilePath()),
		}
	}
	return doctorCheck{name: say("Ayarlar", "Settings"), text: config.ConfigFilePath()}
}

func checkEngine(ctx context.Context, c *replcli.Client, usesProvider bool) doctorCheck {
	say := replcli.Pick
	check := doctorCheck{name: say("Motor", "Engine")}
	installed, err := c.EngineInstalled(ctx)
	switch {
	case err != nil:
		return couldNotCheck(check, err)
	case installed:
		check.text = say("Yerel modelleri çalıştıran llama.cpp kurulu", "llama.cpp, which runs local models, is installed")
	case usesProvider:
		check.text = say("Yerel modelleri çalıştıran motor yok; bir sağlayıcı kullandığın için gerekmiyor", "The engine for local models is missing; you use a provider, so it is not needed")
	default:
		check.state = checkProblem
		check.text = say("Yerel modelleri çalıştıran motor (llama.cpp) yok", "The engine that runs local models (llama.cpp) is missing")
		check.advice = say("memo update kurulumu onarır; Modeller sayfasından da kurabilirsin.", "memo update repairs the installation; the Models page can install it too.")
	}
	return check
}

func checkModels(ctx context.Context, c *replcli.Client, active string, chat replcli.ModelStatus) doctorCheck {
	say := replcli.Pick
	check := doctorCheck{name: say("Modeller", "Models")}
	list, err := c.ListLocalModels(ctx)
	if err != nil {
		return couldNotCheck(check, err)
	}
	chats, embeddings := 0, 0
	for _, m := range list {
		if m.IsEmbedding {
			embeddings++
		} else {
			chats++
		}
	}
	check.text = fmt.Sprintf(say("%d sohbet modeli, %d hafıza modeli indirilmiş", "%d chat models and %d memory models downloaded"), chats, embeddings)
	switch {
	case chat.Running:
		check.text += fmt.Sprintf(say(", çalışan: %s", ", running: %s"), chat.ModelName)
	case active != "":
		// The provider answers.
	case chats == 0:
		check.state = checkProblem
		check.text = say("Cevap verecek bir model yok", "There is no model to answer you")
		check.advice = say("Yerel model: memo model search qwen3. Ya da bir sağlayıcı: memo provider add", "A local model: memo model search qwen3. Or a provider: memo provider add")
	default:
		check.state = checkWarn
		check.text += say(", hiçbiri çalışmıyor", ", none is running")
		check.advice = say("Sohbette /model ile birini başlat.", "Start one with /model in the chat.")
	}
	return check
}

// checkProvider asks the active provider for its model list, the cheapest
// question that needs a valid key.
func checkProvider(ctx context.Context, c *replcli.Client, active string) doctorCheck {
	say := replcli.Pick
	check := doctorCheck{name: say("Sağlayıcı", "Provider")}
	if active == "" {
		check.text = say("Seçili değil; sohbeti yerel model yanıtlar", "None selected; a local model answers")
		return check
	}
	list, err := c.ListProviderModels(ctx, active)
	if err != nil {
		return couldNotCheck(check, err)
	}
	reason := strings.ToLower(list.Error)
	switch {
	case reason == "":
		check.text = fmt.Sprintf(say("%s anahtarı kabul etti (model: %s)", "%s accepted the key (model: %s)"), active, list.Current)
	case strings.Contains(reason, "401") || strings.Contains(reason, "403") || strings.Contains(reason, "api key") || strings.Contains(reason, "unauthorized"):
		check.state = checkProblem
		check.text = fmt.Sprintf(say("%s anahtarı reddetti: %s", "%s refused the key: %s"), active, list.Error)
		check.advice = say("Ayarlar > API Sağlayıcıları'nda anahtarı yenile, ya da: memo provider add", "Enter a new key in Settings > API Providers, or: memo provider add")
	default:
		check.state = checkWarn
		check.text = fmt.Sprintf(say("%s sorulamadı: %s", "%s could not be asked: %s"), active, list.Error)
		check.advice = say("İnternet bağlantına ve sağlayıcının adresine bak.", "Look at your internet connection and the provider's address.")
	}
	return check
}

func checkMemory(ctx context.Context, c *replcli.Client, embedding replcli.ModelStatus) doctorCheck {
	say := replcli.Pick
	check := doctorCheck{name: say("Hafıza", "Memory")}
	enabled, err := c.MemoryEnabled(ctx)
	switch {
	case err != nil:
		return couldNotCheck(check, err)
	case !enabled:
		check.text = say("Kapalı (Ayarlar > Hafıza)", "Switched off (Settings > Memory)")
	case embedding.Running:
		check.text = fmt.Sprintf(say("Açık, hafıza modeli çalışıyor: %s", "On, the memory model is running: %s"), embedding.ModelName)
	default:
		check.state = checkWarn
		check.text = say("Açık, ama hafıza modeli (embedding) çalışmıyor", "On, but the memory model (embedding) is not running")
		check.advice = say("Sohbette /embedding yaz. İndirmek için: memo model search nomic-embed-text", "Type /embedding in the chat. To download one: memo model search nomic-embed-text")
	}
	return check
}

func checkDisk(env doctorEnv) doctorCheck {
	say := replcli.Pick
	check := doctorCheck{name: say("Disk", "Disk")}
	dir := config.DataDir()
	free, err := env.free(dir)
	if errors.Is(err, os.ErrNotExist) { // never started yet
		dir = "."
		free, err = env.free(dir)
	}
	if err != nil {
		return couldNotCheck(check, err)
	}
	gb := float64(free) / 1e9
	check.text = fmt.Sprintf(say("%.1f GB boş (%s)", "%.1f GB free (%s)"), gb, dir)
	switch {
	case gb < 1:
		check.state = checkProblem
		check.advice = say("Yer aç: sohbetler ve hafıza kaydedilemeyebilir.", "Make room: chats and memory may fail to be saved.")
	case gb < 5:
		check.state = checkWarn
		check.advice = say("Bir model indirmek için çoğu zaman 2 ile 10 GB gerekir.", "Downloading a model usually takes 2 to 10 GB.")
	}
	return check
}

// checkPorts looks for other programs on the ports of the model servers.
// chatPort and embeddingPort are the ones Memo's own servers use now, or 0.
func checkPorts(env doctorEnv, chatPort, embeddingPort int) doctorCheck {
	say := replcli.Pick
	check := doctorCheck{name: say("Portlar", "Ports")}
	var taken, keys []string
	for _, p := range []struct {
		port int
		key  string
	}{{env.cfg.Llama.Port, "llama.port"}, {env.cfg.Llama.EmbeddingPort, "llama.embedding_port"}} {
		if p.port <= 0 || p.port == chatPort || p.port == embeddingPort || !env.portBusy(p.port) {
			continue
		}
		taken = append(taken, fmt.Sprint(p.port))
		keys = append(keys, p.key)
	}
	if len(taken) == 0 {
		check.text = fmt.Sprintf(say("%d (Memo), %d ve %d (modeller): başka bir program kullanmıyor", "%d (Memo), %d and %d (models): not used by another program"), env.port, env.cfg.Llama.Port, env.cfg.Llama.EmbeddingPort)
		return check
	}
	check.state = checkWarn
	check.text = fmt.Sprintf(say("Model portunu başka bir şey kullanıyor: %s", "Something else uses a port for models: %s"), strings.Join(taken, ", "))
	check.advice = fmt.Sprintf(say("Kalıntı bir model sunucusuysa memo kill. Başka bir programsa: memo config set %s <boş bir port>", "If it is a left-over model server: memo kill. If it is another program: memo config set %s <a free port>"), keys[0])
	return check
}

func couldNotCheck(check doctorCheck, err error) doctorCheck {
	check.state = checkWarn
	check.text = fmt.Sprintf(replcli.Pick("Bakılamadı: %v", "Could not be checked: %v"), err)
	if strings.Contains(err.Error(), ": 401 ") || strings.Contains(err.Error(), ": 403 ") {
		check.advice = replcli.Pick("--token ile bir yönetici anahtarı ver.", "Pass an admin's token with --token.")
	}
	return check
}

// printDoctor writes the checks and returns the exit code.
func printDoctor(w io.Writer, checks []doctorCheck) int {
	problems, warnings := 0, 0
	for _, c := range checks {
		mark := "✓"
		switch c.state {
		case checkWarn:
			mark = "!"
			warnings++
		case checkProblem:
			mark = "✗"
			problems++
		}
		fmt.Fprintf(w, "%s %-10s %s\n", mark, c.name, c.text)
		if c.advice != "" {
			fmt.Fprintf(w, "  %-10s → %s\n", "", c.advice)
		}
	}
	fmt.Fprintln(w)
	switch {
	case problems > 0:
		fmt.Fprintln(w, replcli.Pick("✗ ile başlayan satırları düzelt, sonra memo doctor ile yeniden bak.", "Fix the lines that start with ✗, then look again with memo doctor."))
		return 1
	case warnings > 0:
		fmt.Fprintln(w, replcli.Pick("Memo çalışır; ! ile başlayan satırlar iyileştirilebilir.", "Memo works; the lines that start with ! could be better."))
	default:
		fmt.Fprintln(w, replcli.Pick("Her şey yolunda.", "Everything is fine."))
	}
	return 0
}
