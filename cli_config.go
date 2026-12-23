package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"memo/internal/bysystem"
	"memo/internal/config"
	"memo/internal/replcli"
)

// runConfigCommand implements `memo config get <key>` / `memo config set
// <key> <value>`. Keys are the same dotted, snake_case names visible in
// config.yaml itself (e.g. "llama.port", "identity.assistant_name").
//
// No running backend is required, but one that is running has to make the
// change itself: it keeps its own copy of the settings and writes the whole
// file at every save, so an edit behind its back was reverted within minutes.
//
// The remote_access section is refused in both directions: it has its own,
// validating commands (`memo remote ...`), and reading it would print
// password and token hashes.
func runConfigCommand(args []string) int {
	args, port, token, err := splitConfigArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) < 2 {
		printConfigUsage()
		return 1
	}
	verb, key := args[0], args[1]

	switch verb {
	case "get":
		if len(args) != 2 {
			printConfigUsage()
			return 1
		}
		if config.IsRemoteAccessKey(key) {
			fmt.Fprintln(os.Stderr, "'remote_access' altındaki anahtarlar için `memo remote` kullan / use `memo remote` for keys under 'remote_access'")
			return 1
		}
		cfg, err := config.Load(config.ConfigFilePath())
		if err != nil {
			fmt.Fprintf(os.Stderr, "config yüklenemedi / failed to load config: %v\n", err)
			return 1
		}
		warnDamagedConfig(cfg)
		val, err := config.KeyValue(cfg, key)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 1
		}
		fmt.Println(val)
		return 0

	case "set":
		if len(args) != 3 {
			printConfigUsage()
			return 1
		}
		client := replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", port))
		if token != "" {
			client.SetToken(token)
		}
		return configSetCmd(client, port, key, args[2])

	default:
		printConfigUsage()
		return 1
	}
}

// configSetCmd changes one setting: through the backend when one answers on
// port, in the file otherwise.
func configSetCmd(client *replcli.Client, port int, key, raw string) int {
	statusCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	statusErr := client.Status(statusCtx)
	cancel()

	if statusErr == nil || strings.Contains(statusErr.Error(), ": 401 ") {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		stored, err := client.SetConfigKey(ctx, key, raw)
		if err != nil {
			if strings.Contains(err.Error(), ": 404 ") {
				fmt.Fprintln(os.Stderr, "Çalışan Memo daha eski bir sürüm ve bu komutu bilmiyor. Yeniden başlat (memo service restart), sonra tekrar dene.")
				fmt.Fprintln(os.Stderr, "The running Memo is an older version that does not know this command. Restart it (memo service restart) and try again.")
				return 1
			}
			fmt.Fprintf(os.Stderr, "ayar değiştirilemedi / could not change the setting: %v\n", err)
			hintIfUnauthorized(err)
			return 1
		}
		printConfigStored(key, raw, stored)
		fmt.Println("Not: çalışan bir model ya da zamanlayıcı eski değeriyle devam eder; emin olmak için: memo service restart")
		fmt.Println("Note: a model or timer that is already running keeps its old value; to be sure: memo service restart")
		return 0
	}

	cfg, err := config.Load(config.ConfigFilePath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "config yüklenemedi / failed to load config: %v\n", err)
		return 1
	}
	warnDamagedConfig(cfg)
	if err := config.SetKey(cfg, key, raw); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	if err := config.Save(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "config kaydedilemedi / failed to save config: %v\n", err)
		return 1
	}
	stored, err := config.KeyValue(cfg, key)
	if err != nil {
		stored = raw
	}
	printConfigStored(key, raw, stored)
	fmt.Printf("%d portunda çalışan bir Memo yok; ayar bir sonraki açılışta geçerli. Başka bir portta çalışıyorsa --port ver.\n", port)
	fmt.Printf("No Memo is running on port %d; the setting applies at the next start. If yours runs on another port, pass --port.\n", port)
	return 0
}

// warnDamagedConfig says where the settings went when config.yaml could not be
// read and Memo goes on without them.
func warnDamagedConfig(cfg *config.AppConfig) {
	if cfg.Recovery != nil {
		fmt.Fprintf(os.Stderr, "config.yaml okunamadı, hasarlı dosya burada / config.yaml could not be read, the damaged file is here: %s\n", cfg.Recovery.File)
	}
}

// printConfigStored reports what was stored, which is not what was asked for
// when the value was out of range.
func printConfigStored(key, raw, stored string) {
	fmt.Printf("✓ %s = %s\n", key, stored)
	if stored != raw {
		fmt.Printf("'%s' bu ayar için geçerli değil ya da farklı yazılıyor; Memo yukarıdaki değeri kaydetti. / '%s' is not valid for this setting or is written differently; Memo stored the value above.\n", raw, raw)
	}
}

// splitConfigArgs takes --port and --token out of args. Everything else stays
// where it is, unlike with splitFlagsAndPositional: a value may start with a
// dash ("memo config set some.number -1").
func splitConfigArgs(args []string) (rest []string, port int, token string, err error) {
	port = bysystem.Port()
	for i := 0; i < len(args); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		switch name {
		case "--port", "-port", "--token", "-token":
		default:
			rest = append(rest, args[i])
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return nil, 0, "", fmt.Errorf("%s bir değer ister / %s needs a value", args[i], args[i])
			}
			i++
			value = args[i]
		}
		if strings.HasSuffix(name, "token") {
			token = value
			continue
		}
		port, err = strconv.Atoi(value)
		if err != nil || port <= 0 || port > 65535 {
			return nil, 0, "", fmt.Errorf("geçersiz port / invalid port: %s", value)
		}
	}
	return rest, port, token, nil
}

func printConfigUsage() {
	fmt.Fprintln(os.Stderr, `kullanım / usage:
  memo config get <key>
  memo config set <key> <value> [--port N] [--token T]

örnek / example:
  memo config get llama.port
  memo config set llama.port 8081`)
}
