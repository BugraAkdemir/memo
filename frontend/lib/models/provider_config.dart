class ConfiguredModel {
  final String id;
  const ConfiguredModel({required this.id});
  factory ConfiguredModel.fromJson(Map<String, dynamic> json) =>
      ConfiguredModel(
        id: json['id'] as String? ?? '');
  Map<String, dynamic> toJson() => {'id': id};
}

/// Provider configuration model — mirrors Go `provider.ProviderConfig`
class ProviderConfig {
  final String type;
  final String name;
  final String? apiKey;
  final String? baseUrl;
  final String model;
  final List<ConfiguredModel> models;
  List<ConfiguredModel> get configuredModels =>
      models.isEmpty && model.isNotEmpty
      ? [ConfiguredModel(id: model)]
      : models;
  List<ConfiguredModel> get chatModels =>
      configuredModels;
  final bool enabled;
  final int priority;
  final double temperature;
  final double topP;
  final int maxTokens;

  /// Model context-window size (tokens). Budgets how much chat history is sent.
  /// 0 = use a sensible default for the provider.
  final int contextTokens;
  final bool connected;
  final String? error;

  /// Reasoning/thinking effort label — deliberately per-provider (mirrors
  /// Go provider.ProviderConfig.EffortLevel), since the valid values (and
  /// even the request shape) differ by vendor. Empty means "let the
  /// provider/model use its own default." See EffortLevels
  /// (provider_config.dart bottom) for where the UI's per-type option
  /// lists come from.
  final String effortLevel;

  /// Said by the backend: what is sent to this provider stays on the computer
  /// Memo runs on.
  final bool onThisComputer;

  const ProviderConfig({
    required this.type,
    required this.name,
    this.apiKey,
    this.baseUrl,
    required this.model,
    this.models = const [],
    this.enabled = false,
    this.priority = 0,
    this.temperature = 0.7,
    this.topP = 0.9,
    this.maxTokens = 0,
    this.contextTokens = 0,
    this.connected = false,
    this.error,
    this.effortLevel = '',
    this.onThisComputer = false,
  });

  factory ProviderConfig.fromJson(Map<String, dynamic> json) {
    return ProviderConfig(
      type: json['type'] as String? ?? '',
      name: json['name'] as String? ?? '',
      apiKey: json['api_key'] as String?,
      baseUrl: json['base_url'] as String?,
      model: json['model'] as String? ?? '',
      models: (json['models'] as List? ?? [])
          .whereType<Map<String, dynamic>>()
          .map(ConfiguredModel.fromJson)
          .toList(),
      enabled: json['enabled'] as bool? ?? false,
      priority: json['priority'] as int? ?? 0,
      temperature: (json['temperature'] as num?)?.toDouble() ?? 0.7,
      topP: (json['top_p'] as num?)?.toDouble() ?? 0.9,
      maxTokens: json['max_tokens'] as int? ?? 0,
      contextTokens: json['context_tokens'] as int? ?? 0,
      connected: json['connected'] as bool? ?? false,
      error: json['error'] as String?,
      effortLevel: json['effort_level'] as String? ?? '',
      onThisComputer: json['on_this_computer'] == true,
    );
  }

  Map<String, dynamic> toJson() {
    return {
      'type': type,
      'name': name,
      'api_key': apiKey ?? '',
      'base_url': baseUrl ?? '',
      'model': model,
      'models': models.map((m) => m.toJson()).toList(),
      'enabled': enabled,
      'priority': priority,
      'temperature': temperature,
      'top_p': topP,
      'max_tokens': maxTokens,
      'context_tokens': contextTokens,
      'effort_level': effortLevel,
    };
  }

  ProviderConfig copyWith({
    String? type,
    String? name,
    String? apiKey,
    String? baseUrl,
    String? model,
    List<ConfiguredModel>? models,
    bool? enabled,
    int? priority,
    double? temperature,
    double? topP,
    int? maxTokens,
    int? contextTokens,
    bool? connected,
    String? error,
    String? effortLevel,
  }) {
    return ProviderConfig(
      type: type ?? this.type,
      name: name ?? this.name,
      apiKey: apiKey ?? this.apiKey,
      baseUrl: baseUrl ?? this.baseUrl,
      model: model ?? this.model,
      models: models ?? this.models,
      enabled: enabled ?? this.enabled,
      priority: priority ?? this.priority,
      temperature: temperature ?? this.temperature,
      topP: topP ?? this.topP,
      maxTokens: maxTokens ?? this.maxTokens,
      contextTokens: contextTokens ?? this.contextTokens,
      connected: connected ?? this.connected,
      error: error ?? this.error,
      effortLevel: effortLevel ?? this.effortLevel,
      onThisComputer: onThisComputer,
    );
  }
}

/// What is known about each provider type.
class ProviderDefaults {
  /// The model a new provider starts with, until the vendor's own list is known.
  static const Map<String, String> defaultModels = {
    // These three change their line-up too often for a fixed id: the first
    // suitable model of the list the key gives access to is filled in instead.
    'openai': '',
    'gemini': '',
    'grok': '',
    'groq': 'openai/gpt-oss-20b',
    'claude': 'claude-sonnet-5-6',
    'openrouter': 'openai/gpt-4o',
    'ollama': 'llama3',
    'opencode-zen': '',
    'opencode-go': '',
    'kilo': 'kilo-auto/balanced',
    'cline': 'anthropic/claude-opus-5',
    'claude-code-cli': 'claude-code',
    'codex-cli': 'codex',
    'web-chatgpt': 'chatgpt-web',
    'web-claude': 'claude-web',
  };

  static const Map<String, String> defaultBaseUrls = {
    'openai': 'https://api.openai.com/v1',
    'gemini': 'https://generativelanguage.googleapis.com/v1beta',
    'grok': 'https://api.x.ai/v1',
    'groq': 'https://api.groq.com/openai/v1',
    'claude': 'https://api.anthropic.com/v1',
    'openrouter': 'https://openrouter.ai/api/v1',
    'ollama': 'http://127.0.0.1:11434/v1',
    'opencode-zen': 'https://opencode.ai/zen/v1',
    'opencode-go': 'https://opencode.ai/zen/go/v1',
    'kilo': 'https://api.kilo.ai/api/gateway',
    'cline': 'https://api.cline.bot/api/v1',
  };

  static const Map<String, String> displayNames = {
    'openai': 'OpenAI',
    'gemini': 'Google Gemini',
    'grok': 'xAI Grok',
    'groq': 'Groq',
    'claude': 'Anthropic Claude',
    'openrouter': 'OpenRouter',
    'ollama': 'Ollama',
    'opencode-zen': 'OpenCode Zen',
    'opencode-go': 'OpenCode Go',
    'kilo': 'Kilo Code',
    'cline': 'Cline',
    'claude-code-cli': 'Claude Code (CLI)',
    'codex-cli': 'Codex (CLI)',
    'web-chatgpt': 'ChatGPT (Web)',
    'web-claude': 'Claude (Web)',
    'custom': 'Özel (OpenAI uyumlu)',
    'custom-anthropic': 'Özel (Anthropic uyumlu)',
  };

  static const Map<String, String> _keyPrefixes = {
    'sk-ant-': 'claude',
    'sk-or-': 'openrouter',
    'sk-proj-': 'openai',
    'sk-svcacct-': 'openai',
    'gsk_': 'groq',
    'xai-': 'grok',
    'AIza': 'gemini',
  };

  /// The provider an API key belongs to, null when its look does not tell: a
  /// bare "sk-" is used by many.
  static String? typeFromKey(String key) {
    for (final entry in _keyPrefixes.entries) {
      if (key.startsWith(entry.key)) return entry.value;
    }
    return null;
  }

  /// Where the user gets an API key for each provider. Shown as a tappable
  /// "Anahtar al →" link so adding a provider doesn't require hunting the web.
  static const Map<String, String> apiKeyUrls = {
    'openai': 'https://platform.openai.com/api-keys',
    'gemini': 'https://aistudio.google.com/app/apikey',
    'grok': 'https://console.x.ai',
    'groq': 'https://console.groq.com/keys',
    'claude': 'https://console.anthropic.com/settings/keys',
    'openrouter': 'https://openrouter.ai/keys',
    'opencode-zen': 'https://opencode.ai/zen',
    'opencode-go': 'https://opencode.ai/zen',
    'kilo': 'https://app.kilo.ai/profile',
    'cline': 'https://app.cline.bot/dashboard/account?tab=api-keys',
  };

  /// One-line, plain-language hint about each provider shown under the picker.
  static const Map<String, String> hints = {
    'openai': 'ChatGPT\'nin arkasındaki modeller (GPT-4o).',
    'gemini': 'Google\'ın modelleri — cömert ücretsiz kota.',
    'grok': 'xAI\'nin Grok modelleri (X Premium).',
    'groq': 'Çok hızlı, açık kaynak modeller — ücretsiz başla.',
    'claude': 'Anthropic Claude — uzun bağlam ve kod için güçlü.',
    'openrouter': 'Tek anahtarla yüzlerce modele eriş.',
    'ollama': 'Bilgisayarında yerel model çalıştır — anahtar gerekmez.',
    'opencode-zen': 'OpenCode\'un kullandığın kadar öde modeli — ücretsiz modelleri yalnızca OpenCode uygulamasında çalışır.',
    'opencode-go': 'OpenCode\'un abonelik modeli.',
    'kilo': 'Kilo Code\'un yüzlerce modele tek anahtarla erişim sağlayan gateway\'i — bazı modeller ücretsiz.',
    'cline': 'Cline\'ın kendi API gateway\'i — Claude, Gemini, GPT ve yüzlerce model tek anahtarla, bazıları ücretsiz.',
    'claude-code-cli':
        'Bilgisayarında kurulu Claude Code CLI\'ı kullanır — dosya/komut çalıştırma yetkisi olan gerçek bir ajan, sadece bir sohbet API\'si değil. API anahtarı gerekmez.',
    'codex-cli':
        'Bilgisayarında kurulu Codex CLI\'ı kullanır — dosya/komut çalıştırma yetkisi olan gerçek bir ajan, sadece bir sohbet API\'si değil. API anahtarı gerekmez.',
    'custom': 'Herhangi bir OpenAI uyumlu endpoint. Base URL\'i sen girersin.',
    'custom-anthropic':
        'Herhangi bir Anthropic Messages API uyumlu endpoint (kendi proxy\'n dahil). Base URL\'i sen girersin — tool-calling Anthropic\'in kendi formatında gönderilir, OpenAI şekline çevrilmez.',
  };

  /// Provider types backed by a local CLI subprocess (internal/agentcli),
  /// not an HTTP API — per-chat selectable, never the app-wide active
  /// provider (see chat_screen.dart's _QuickModelDropdown).
  static const Set<String> cliTypes = {'claude-code-cli', 'codex-cli'};

  static bool isCLIType(String type) => cliTypes.contains(type);

  /// Web chats (Beta): ChatGPT / claude.ai driven through a browser window.
  /// They are created from Settings → Web chat (where the notice is
  /// confirmed), never from the provider picker, and have no API key.
  static const Set<String> webChatTypes = {'web-chatgpt', 'web-claude'};

  static bool isWebChatType(String type) => webChatTypes.contains(type);

  /// Providers whose available models are fetched dynamically from the API
  /// (via /api/providers/models, or — for openrouter/kilo — their own
  /// dedicated pricing/free-aware endpoint) instead of the user typing one
  /// by hand: everything that is an API.
  static bool hasModelBrowser(String type) => !isCLIType(type) && !isWebChatType(type);

  /// Providers whose model browser is free-aware (each model carries a real
  /// is_free flag, server-derived from pricing or an id-suffix convention —
  /// see fetchOpenRouterModels/fetchKiloModels/fetchClineModels) — a strict
  /// subset of hasModelBrowser. Gates the one-click "pick a free model automatically" action
  /// next to the model field — the whole point of this set is that a user
  /// who doesn't understand pricing/model-ID syntax can still end up on a
  /// genuinely free model for any of these three, not just OpenRouter.
  /// OpenCode Zen is not one of them: its "-free" models refuse every client
  /// but OpenCode's own app, so the backend does not even list them.
  static bool hasFreeModelCatalog(String type) =>
      type == 'openrouter' || type == 'kilo' || type == 'cline';

  /// Providers with a real, no-cost way to get a working model — either a
  /// free-tagged model in hasFreeModelCatalog's own catalog, or (Gemini,
  /// Groq, Ollama) a generous free API tier / local-only runtime with no
  /// hosted cost at all. Drives the "Ücretsiz" badge in the provider type
  /// picker — grounded in the same claims the hints map above already makes
  /// for gemini/groq ("cömert ücretsiz kota" / "ücretsiz başla"), not a new
  /// judgment call. Deliberately does NOT include claude-code-cli/codex-cli
  /// (their own CLI subscriptions aren't free) or opencode-go (a paid
  /// subscription tier, see its own hint) — badging those "free" would be
  /// wrong, not just unhelpful.
  static bool hasGenuineFreeTier(String type) =>
      hasFreeModelCatalog(type) || type == 'gemini' || type == 'groq' || type == 'ollama';

  /// Providers that need no API key (local). Custom endpoints often need one,
  /// but not always (local proxies), so it's treated as optional there.
  static bool needsApiKey(String type) =>
      type != 'ollama' &&
      type != 'custom' &&
      type != 'custom-anthropic' &&
      !isCLIType(type) &&
      !isWebChatType(type);

  /// Providers that require the user to supply a Base URL (no sensible default).
  static bool needsBaseUrl(String type) =>
      type == 'custom' || type == 'custom-anthropic';
}
