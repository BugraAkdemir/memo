import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:url_launcher/url_launcher.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/provider_config.dart';
import '../models/provider_models.dart';
import '../providers/chat_provider.dart';
import '../providers/image_config_provider.dart';
import '../providers/learning_provider.dart';
import '../providers/orchestra_provider.dart';
import '../providers/provider_provider.dart';
import '../core/friendly_error.dart';
import 'model_sources_card.dart';

/// Adds or edits an API provider. Closes with the saved provider's name, or with
/// null when nothing was saved. A new provider is the one chats use from then on
/// (a CLI agent excepted: that one belongs to a single chat).
class ProviderConfigDialog extends ConsumerStatefulWidget {
  final ProviderConfig? existing;

  /// The provider type a new connection starts with.
  final String? initialType;

  /// Told the name it was saved under, which can differ from the typed one.
  final ValueChanged<String>? onSaved;

  /// Shows the other ways to get a model above the form. Off where they are on
  /// the page behind the dialog anyway.
  final bool showSources;

  const ProviderConfigDialog({
    super.key,
    this.existing,
    this.initialType,
    this.onSaved,
    this.showSources = false,
  });

  @override
  ConsumerState<ProviderConfigDialog> createState() =>
      _ProviderConfigDialogState();
}

/// What the vendor answered when asked for its models with the key in the field.
class _KeyCheck {
  /// In words, null when the list came.
  final String? error;
  final List<String> models;

  /// The model to start with, '' when the vendor lists none.
  final String suggested;

  /// Getting the list proved the key; some vendors show theirs to everybody.
  final bool proven;

  const _KeyCheck({this.error, this.models = const [], this.suggested = '', this.proven = false});

  bool get ok => error == null;
}

class _ProviderConfigDialogState
    extends ConsumerState<ProviderConfigDialog> {
  late String _type;
  late TextEditingController _nameCtrl;
  late TextEditingController _apiKeyCtrl;
  late TextEditingController _baseUrlCtrl;
  late TextEditingController _modelCtrl;
  late TextEditingController _contextCtrl;
  late TextEditingController _priorityCtrl;
  late bool _enabled;
  bool _testing = false;
  bool _pickingFreeModel = false;
  bool? _testResult;
  bool _isSaving = false;
  bool _showAdvanced = false;
  bool _obscureKey = true;
  String? _saveError;

  /// What became of the last press on "Select" or "Pick a free model", shown
  /// under the model field. Not a SnackBar: that one appears behind this dialog.
  String? _notice;
  bool _noticeGood = false;
  String? _linkError;
  String _effortLevel = '';
  List<ConfiguredModel> _models = [];
  List<String> _availableEffortLevels = [];
  bool _loadingEffortLevels = false;

  /// Why the last connection test failed, in words.
  String? _testError;

  Timer? _keyTimer;

  /// Raised whenever the key, address or type changes: an answer to an earlier
  /// question must not be shown for the new one.
  int _checkSeq = 0;
  bool _checkingKey = false;
  _KeyCheck? _keyCheck;

  /// The key and address last looked at. A text controller also reports moves of
  /// the cursor, which change nothing.
  late String _lastInput;
  late String _lastKey;

  /// What was in the fields when the dialog opened.
  late final String _openedInput;

  /// The input for which the person has been told that the check failed; saving
  /// it again means "save it all the same".
  String? _warnedInput;

  /// The model Memo filled in by itself, and may therefore replace.
  String? _autoModel;

  /// The type was picked from the look of the key.
  bool _recognisedKey = false;

  // Claude Code and Codex are switched on in Settings › CLI Connections, where
  // it is said what they may do.
  final _types = [
    'openai',
    'gemini',
    'grok',
    'groq',
    'claude',
    'openrouter',
    'opencode-zen',
    'opencode-go',
    'kilo',
    'cline',
    'ollama',
    'custom',
    'custom-anthropic',
  ];

  @override
  void initState() {
    super.initState();
    final existing = widget.existing;
    _models = List.of(existing?.configuredModels ?? []);
    _type = existing?.type ?? widget.initialType ?? 'openai';
    _nameCtrl = TextEditingController(
      text: existing?.name ?? ProviderDefaults.displayNames[_type] ?? _type,
    );
    _apiKeyCtrl = TextEditingController(text: existing?.apiKey ?? '');
    _baseUrlCtrl = TextEditingController(
      text: existing?.baseUrl ?? ProviderDefaults.defaultBaseUrls[_type] ?? '',
    );
    _modelCtrl = TextEditingController(
      text: existing?.model ?? ProviderDefaults.defaultModels[_type] ?? '',
    );
    if (existing == null) _autoModel = _modelCtrl.text;
    _contextCtrl = TextEditingController(
      text: (existing?.contextTokens ?? 0) > 0
          ? '${existing?.contextTokens ?? 0}'
          : '',
    );
    _priorityCtrl = TextEditingController(
      text: (existing?.priority ?? 0) > 0
          ? '${existing?.priority ?? 0}'
          : '',
    );
    // New providers default to ENABLED. Previously they were added disabled,
    // so users would add a provider, see nothing work, and not know why.
    _enabled = existing?.enabled ?? true;

    // A test result only describes the field values at the moment it ran.
    // Without this, editing the API key/URL/model after a successful test
    // left the stale "✅ Bağlandı" indicator showing — looking like *these*
    // (now different, untested) values were confirmed working.
    _apiKeyCtrl.addListener(_invalidateTestResult);
    _baseUrlCtrl.addListener(_invalidateTestResult);
    _modelCtrl.addListener(_invalidateTestResult);
    _openedInput = _lastInput = _input;
    _lastKey = _apiKeyCtrl.text.trim();
    _apiKeyCtrl.addListener(_onKeyOrAddressEdited);
    _baseUrlCtrl.addListener(_onKeyOrAddressEdited);

    _effortLevel = existing?.effortLevel ?? '';
    _loadEffortLevels();
  }

  void _invalidateTestResult() {
    if (_testResult != null) {
      setState(() {
        _testResult = null;
        _testError = null;
      });
    }
  }

  void _showNotice(String text, {bool good = false}) => setState(() {
        _notice = text;
        _noticeGood = good;
      });

  String get _input => '$_type\n${_apiKeyCtrl.text.trim()}\n${_baseUrlCtrl.text.trim()}';

  void _onKeyOrAddressEdited() {
    if (_input == _lastInput) return;
    _lastInput = _input;
    final key = _apiKeyCtrl.text.trim();
    final newKey = key != _lastKey;
    _lastKey = key;
    if (newKey) _recognisedKey = false;
    if (newKey && widget.existing == null && !ProviderDefaults.needsBaseUrl(_type)) {
      final type = ProviderDefaults.typeFromKey(key);
      if (type != null && type != _type) {
        _onTypeChanged(type, recognised: true); // starts the check as well
        return;
      }
    }
    _startKeyCheckSoon();
  }

  /// Whether the vendor can be asked for its models with what is in the fields.
  bool get _canListModels {
    if (!ProviderDefaults.hasModelBrowser(_type)) return false;
    if (ProviderDefaults.needsApiKey(_type)) return _apiKeyCtrl.text.trim().length >= 8;
    if (ProviderDefaults.needsBaseUrl(_type)) {
      final host = Uri.tryParse(_baseUrlCtrl.text.trim())?.host ?? '';
      return host.isNotEmpty;
    }
    return true;
  }

  /// Checks the key by itself a moment after the last change, so that a pasted
  /// key is answered at once and a typed one is not asked about at every letter.
  void _startKeyCheckSoon() {
    _keyTimer?.cancel();
    setState(() {
      _checkSeq++;
      _checkingKey = false;
      _keyCheck = null;
      _saveError = null;
      _notice = null;
      _linkError = null;
    });
    if (_canListModels) _keyTimer = Timer(const Duration(milliseconds: 600), _checkKey);
  }

  /// One cheap call that lists the models: it tells whether the key works and
  /// which models there really are.
  Future<void> _checkKey() async {
    _keyTimer?.cancel();
    final seq = ++_checkSeq;
    setState(() {
      _checkingKey = true;
      _keyCheck = null;
    });
    _KeyCheck check;
    try {
      final result = await ref.read(apiClientProvider).fetchProviderModels(
            type: _type,
            apiKey: _apiKeyCtrl.text.trim(),
            baseUrl: _baseUrlCtrl.text.trim(),
          );
      if (result['status'] == 'ok') {
        final models = result['models'];
        final suggested = result['default'];
        check = _KeyCheck(
          models: models is List ? models.whereType<String>().toList() : const [],
          suggested: suggested is String ? suggested : '',
          proven: result['key_checked'] == true,
        );
      } else {
        final error = result['error'];
        check = _KeyCheck(
          error: error is String && error.isNotEmpty ? error : L10n.t('models_fetch_error_short'),
        );
      }
    } catch (e) {
      check = _KeyCheck(error: FriendlyError.describeGeneric(e));
    }
    if (!mounted || seq != _checkSeq) return;
    setState(() {
      _checkingKey = false;
      _keyCheck = check;
      final model = _modelCtrl.text.trim();
      if (check.suggested.isNotEmpty && (model.isEmpty || model == _autoModel)) {
        _modelCtrl.text = check.suggested;
        _autoModel = check.suggested;
      }
    });
  }

  /// Types whose effort-level discovery depends on the chosen model, not
  /// just the type — mirrors the backend's effortDiscoveredTypes
  /// (handlers_oauth.go). Gates the manual refresh button, since these are
  /// the only types where re-checking after editing the model field
  /// matters.
  static const _modelDependentEffortTypes = {'openrouter', 'claude', 'gemini', 'ollama', 'subscriptions'};
  bool get _effortLevelsAreModelDependent => widget.existing?.name == kSubscriptionsProviderName || _modelDependentEffortTypes.contains(_type);

  /// Refetches which effort labels _type + the current model field actually
  /// accepts — see MemoApiClient.getEffortLevels's doc comment. Called on
  /// init, on type change, and via the manual refresh button next to the
  /// dropdown for the live-discovered types (model text isn't watched live
  /// to avoid a network call per keystroke). Passing model unconditionally
  /// is harmless for types that don't use it — the backend just ignores it.
  Future<void> _loadEffortLevels() async {
    setState(() => _loadingEffortLevels = true);
    List<String> levels;
    try {
      levels = await ref
          .read(apiClientProvider)
          .getEffortLevels(widget.existing?.name == kSubscriptionsProviderName ? 'subscriptions' : _type, model: _modelCtrl.text.trim());
    } catch (_) {
      levels = [];
    }
    if (!mounted) return;
    setState(() {
      _availableEffortLevels = levels;
      _loadingEffortLevels = false;
      // A level that's no longer in the fresh list (type changed, or this
      // OpenRouter model doesn't support what a previous model did) must
      // not linger as a silently-invalid selection.
      if (_effortLevel.isNotEmpty && !levels.contains(_effortLevel)) {
        _effortLevel = '';
      }
    });
  }

  @override
  void dispose() {
    _keyTimer?.cancel();
    _nameCtrl.dispose();
    _apiKeyCtrl.dispose();
    _baseUrlCtrl.dispose();
    _modelCtrl.dispose();
    _contextCtrl.dispose();
    _priorityCtrl.dispose();
    super.dispose();
  }

  void _onTypeChanged(String? type, {bool recognised = false}) {
    if (type == null) return;
    setState(() {
      _type = type;
      _recognisedKey = recognised;
      _models = [];
      _nameCtrl.text = ProviderDefaults.displayNames[type] ?? type;
      if (_baseUrlCtrl.text.isEmpty ||
          ProviderDefaults.defaultBaseUrls.values
              .any((v) => v == _baseUrlCtrl.text)) {
        _baseUrlCtrl.text =
            ProviderDefaults.defaultBaseUrls[type] ?? '';
      }
      if (_modelCtrl.text.isEmpty ||
          _modelCtrl.text == _autoModel ||
          ProviderDefaults.defaultModels.values
              .any((v) => v == _modelCtrl.text)) {
        _modelCtrl.text =
            ProviderDefaults.defaultModels[type] ?? '';
        _autoModel = _modelCtrl.text;
      }
      _lastInput = _input;
    });
    _startKeyCheckSoon();
    _loadEffortLevels();
  }

  Future<void> _pickProviderType(BuildContext context) async {
    final selected = await showDialog<String>(
      context: context,
      builder: (_) => _ProviderTypePickerDialog(types: _types, current: _type),
    );
    if (selected != null && selected != _type) {
      _onTypeChanged(selected);
    }
  }

  /// Provider types whose /models catalog needs no API key at all —
  /// verified live against each real endpoint (kilo.ai/docs/gateway/
  /// models-and-providers for Kilo; opencode.ai/zen/v1/models answers
  /// with no Authorization header for OpenCode Zen; api.cline.bot/api/v1/
  /// models answered 200 with a full catalog to an unauthenticated curl for
  /// Cline) — so these are the ones that can browse before a key is ever
  /// entered. Every other type still requires one first since their
  /// /models calls actually forward it upstream.
  static const _keylessBrowserTypes = {'kilo', 'opencode-zen', 'cline'};

  Future<void> _openModelBrowser() async {
    if (_notice != null) setState(() => _notice = null);
    final baseUrl = _baseUrlCtrl.text.trim();
    if (ProviderDefaults.needsBaseUrl(_type) && baseUrl.isEmpty) {
      _showNotice(L10n.t('custom_base_url_required'));
      return;
    }
    final apiKey = _apiKeyCtrl.text.trim();
    if (apiKey.isEmpty &&
        !_keylessBrowserTypes.contains(_type) &&
        ProviderDefaults.needsApiKey(_type)) {
      _showNotice(L10n.t('enter_api_key_first'));
      return;
    }

    final selected = switch (_type) {
      'openrouter' => await _browseOpenRouterModels(apiKey),
      'kilo' => await _browseKiloModels(),
      'opencode-zen' => await _browseOpenCodeZenModels(),
      'cline' => await _browseClineModels(),
      _ => await _browseGenericModels(),
    };

    if (selected != null) {
      _modelCtrl.text = selected;
      setState(() {
        if (!_models.any((m) => m.id == selected)) {
          _models.add(ConfiguredModel(id: selected));
        }
      });
    }
  }

  /// One-click alternative to _openModelBrowser for the four providers in
  /// ProviderDefaults.hasFreeModelCatalog: fetches the same catalog the
  /// browse dialog would show, but instead of making the user scan a list
  /// for the green "Ücretsiz" badge themselves, picks the first free model
  /// itself and fills the field directly. This is the actual point of the
  /// whole free-tier redesign — someone who has never heard of "pricing" or
  /// "model ID" can still end up on a real, working, $0 model in one tap.
  Future<void> _pickFreeModelAutomatically() async {
    final apiKey = _apiKeyCtrl.text.trim();
    if (apiKey.isEmpty && !_keylessBrowserTypes.contains(_type)) {
      _showNotice(L10n.t('enter_api_key_first'));
      return;
    }

    setState(() {
      _pickingFreeModel = true;
      _notice = null;
    });
    List<Map<String, dynamic>>? models;
    try {
      final api = ref.read(apiClientProvider);
      final result = switch (_type) {
        'openrouter' => await api.fetchOpenRouterModels(apiKey),
        'kilo' => await api.fetchKiloModels(),
        'cline' => await api.fetchClineModels(),
        _ => <String, dynamic>{'status': 'error', 'error': 'unsupported type'},
      };
      if (result['status'] == 'ok') {
        final raw = result['models'];
        models = (raw is List) ? raw.cast<Map<String, dynamic>>() : <Map<String, dynamic>>[];
      } else if (mounted) {
        _showNotice('${result['error'] ?? L10n.t('models_fetch_error_short')}');
      }
    } catch (e) {
      if (mounted) {
        _showNotice(L10n.t('models_fetch_error', {'e': FriendlyError.describeGeneric(e)}));
      }
    } finally {
      if (mounted) setState(() => _pickingFreeModel = false);
    }
    if (models == null || !mounted) return;

    final free = models.where((m) => (m['is_free'] as bool?) ?? false).toList()
      ..sort((a, b) => ((a['id'] as String?) ?? '').compareTo((b['id'] as String?) ?? ''));
    if (free.isEmpty) {
      _showNotice(L10n.t('pick_free_model_none_found'));
      return;
    }

    final pickedId = free.first['id'] as String;
    setState(() => _modelCtrl.text = pickedId);
    _showNotice(L10n.t('pick_free_model_success', {'model': pickedId}), good: true);
  }

  Future<String?> _browseOpenRouterModels(String apiKey) async {
    final api = ref.read(apiClientProvider);

    Map<String, dynamic> result;
    try {
      result = await api.fetchOpenRouterModels(apiKey);
    } catch (e) {
      if (mounted) {
        _showNotice(L10n.t('models_fetch_error', {'e': FriendlyError.describeGeneric(e)}));
      }
      return null;
    }

    if (result['status'] != 'ok') {
      if (mounted) {
        _showNotice('${result['error'] ?? L10n.t('models_fetch_error_short')}');
      }
      return null;
    }

    final rawModels = result['models'];
    final models = (rawModels is List) ? rawModels.cast<Map<String, dynamic>>() : <Map<String, dynamic>>[];
    if (!mounted) return null;

    return showDialog<String>(
      context: context,
      builder: (_) => _ModelBrowserDialog(
        models: models,
        title: L10n.t('openrouter_models'),
      ),
    );
  }

  /// Kilo Code AI Gateway's model browser — same rich pricing/free-aware
  /// dialog as OpenRouter's (their /models response shapes match closely
  /// enough to reuse _ModelBrowserDialog verbatim), fed by the dedicated
  /// /api/kilo/models endpoint (internal/webserver's handleKiloModels)
  /// rather than the generic plain-string one _browseGenericModels uses,
  /// since Kilo's real endpoint carries pricing/context/isFree metadata the
  /// generic ListModels interface (Provider.ListModels: []string) can't.
  Future<String?> _browseKiloModels() async {
    final api = ref.read(apiClientProvider);

    Map<String, dynamic> result;
    try {
      result = await api.fetchKiloModels();
    } catch (e) {
      if (mounted) {
        _showNotice(L10n.t('models_fetch_error', {'e': FriendlyError.describeGeneric(e)}));
      }
      return null;
    }

    if (result['status'] != 'ok') {
      if (mounted) {
        _showNotice('${result['error'] ?? L10n.t('models_fetch_error_short')}');
      }
      return null;
    }

    final rawModels = result['models'];
    final models = (rawModels is List) ? rawModels.cast<Map<String, dynamic>>() : <Map<String, dynamic>>[];
    if (!mounted) return null;

    return showDialog<String>(
      context: context,
      builder: (_) => _ModelBrowserDialog(
        models: models,
        title: L10n.t('kilo_models'),
      ),
    );
  }

  /// OpenCode Zen's rich, free-aware model browser — same pattern as
  /// [_browseKiloModels]. Deliberately not built for OpenCode Go: its
  /// catalog has essentially no free models worth sorting to the top, so
  /// Go keeps using [_browseGenericModels] (see handleOpenCodeZenModels'
  /// own doc comment, internal/webserver/handlers_oauth.go, for the exact
  /// numbers behind that call).
  Future<String?> _browseOpenCodeZenModels() async {
    final api = ref.read(apiClientProvider);

    Map<String, dynamic> result;
    try {
      result = await api.fetchOpenCodeZenModels();
    } catch (e) {
      if (mounted) {
        _showNotice(L10n.t('models_fetch_error', {'e': FriendlyError.describeGeneric(e)}));
      }
      return null;
    }

    if (result['status'] != 'ok') {
      if (mounted) {
        _showNotice('${result['error'] ?? L10n.t('models_fetch_error_short')}');
      }
      return null;
    }

    final rawModels = result['models'];
    final models = (rawModels is List) ? rawModels.cast<Map<String, dynamic>>() : <Map<String, dynamic>>[];
    if (!mounted) return null;

    return showDialog<String>(
      context: context,
      builder: (_) => _ModelBrowserDialog(
        models: models,
        title: L10n.t('opencode_zen_models'),
      ),
    );
  }

  /// Cline's rich, free-aware model browser — same pattern as
  /// [_browseOpenCodeZenModels], fed by the dedicated /api/cline/models
  /// endpoint (internal/webserver's handleClineModels) so the ":free"
  /// suffix Cline marks free models with shows up as a real is_free flag
  /// here, instead of falling through to the plain generic string-list
  /// browser every other provider without a dedicated endpoint gets.
  Future<String?> _browseClineModels() async {
    final api = ref.read(apiClientProvider);

    Map<String, dynamic> result;
    try {
      result = await api.fetchClineModels();
    } catch (e) {
      if (mounted) {
        _showNotice(L10n.t('models_fetch_error', {'e': FriendlyError.describeGeneric(e)}));
      }
      return null;
    }

    if (result['status'] != 'ok') {
      if (mounted) {
        _showNotice('${result['error'] ?? L10n.t('models_fetch_error_short')}');
      }
      return null;
    }

    final rawModels = result['models'];
    final models = (rawModels is List) ? rawModels.cast<Map<String, dynamic>>() : <Map<String, dynamic>>[];
    if (!mounted) return null;

    return showDialog<String>(
      context: context,
      builder: (_) => _ModelBrowserDialog(
        models: models,
        title: L10n.t('cline_models'),
      ),
    );
  }

  /// Model browser for the providers that only list ids, no prices. Uses the list
  /// the key check already brought; a failure is shown under the key.
  Future<String?> _browseGenericModels() async {
    if (_keyCheck?.ok != true) await _checkKey();
    final check = _keyCheck;
    if (!mounted || check == null || !check.ok) return null;

    return showDialog<String>(
      context: context,
      builder: (_) => _SimpleModelBrowserDialog(
        title: '${ProviderDefaults.displayNames[_type] ?? _type} — ${L10n.t('fetching_models')}',
        models: check.models,
      ),
    );
  }

  Future<void> _testConnection() async {
    setState(() {
      _testing = true;
      _testResult = null;
      _testError = null;
    });
    final config = ProviderConfig(
      type: _type,
      name: _nameCtrl.text.trim(),
      apiKey: _apiKeyCtrl.text.trim(),
      baseUrl: _baseUrlCtrl.text.trim(),
      model: _modelCtrl.text.trim(),
    );
    // Not through the provider list's notifier: that one reports a failed request
    // on the screen behind this dialog.
    var connected = false;
    String? error;
    try {
      final result = await ref.read(apiClientProvider).testProvider(config);
      connected = result['connected'] == true;
      final text = result['error'];
      if (text is String && text.isNotEmpty) error = text;
    } catch (e) {
      error = FriendlyError.describeGeneric(e);
    }
    if (!mounted) return;
    setState(() {
      _testing = false;
      _testResult = connected;
      _testError = connected ? null : error;
    });
  }

  /// Tries a saved provider with one short message, after the dialog is gone: a
  /// key can be fine and still have no credit. Speaks up only when it fails.
  static Future<void> _tryOut(ProviderContainer container, ProviderConfig config) async {
    try {
      final result = await container.read(apiClientProvider).testProvider(config);
      container.invalidate(providerListProvider); // its card shows the outcome
      if (result['connected'] == true) return;
      final error = result['error'];
      container.read(errorMessageProvider.notifier).state = L10n.t('provider_saved_but_fails', {
        'name': config.name,
        'e': error is String ? error : '',
      });
    } catch (e) {
      debugPrint('provider: could not try out the saved provider: $e');
    }
  }

  Future<void> _openKeyUrl() async {
    final url = ProviderDefaults.apiKeyUrls[_type];
    if (url == null) return;
    final uri = Uri.parse(url);
    if (!await launchUrl(uri, mode: LaunchMode.externalApplication)) {
      if (mounted) {
        setState(() => _linkError = L10n.t('link_open_failed', {'url': url}));
      }
    }
  }

  /// Returns [base], or "[base] 2", "[base] 3"… so it doesn't collide with an
  /// existing provider name (providers are keyed by name on the backend).
  String _uniqueName(String base, {String? exclude}) {
    final existingNames = (ref.read(providerListProvider).valueOrNull ?? [])
        .where((p) => !(exclude == null && _isTemplate(p)))
        .map((p) => p.name)
        .where((n) => n != exclude)
        .toSet();
    if (!existingNames.contains(base)) return base;
    for (var i = 2; i < 100; i++) {
      final candidate = '$base $i';
      if (!existingNames.contains(candidate)) return candidate;
    }
    return '$base ${DateTime.now().millisecondsSinceEpoch}';
  }

  /// An entry older installers wrote for every known provider: switched off and
  /// without a key. The first real connection of that type takes its place
  /// instead of becoming "OpenAI 2".
  bool _isTemplate(ProviderConfig p) =>
      p.type == _type &&
      !p.enabled &&
      (p.apiKey ?? '').isEmpty &&
      (ProviderDefaults.needsApiKey(p.type) || (p.baseUrl ?? '').isEmpty);

  Future<void> _save() async {
    if (_isSaving) return;

    // These used to show as a SnackBar — invisible in practice, since this
    // dialog is itself a modal Dialog: ScaffoldMessenger.of(context) bubbles
    // up to the app's root Scaffold, which sits BEHIND the modal barrier
    // (same class of bug already fixed once for MemoryImportTab — see
    // AGENTS.md). A click that silently fails a validation guard looks
    // exactly like "nothing happened". Shown as an inline banner instead,
    // which is guaranteed visible regardless of the dialog stack.
    setState(() => _saveError = null);

    // Guard the one mistake that silently breaks everything: saving a
    // key-requiring provider with an empty API key.
    if (ProviderDefaults.needsApiKey(_type) && _apiKeyCtrl.text.trim().isEmpty) {
      setState(() => _saveError = L10n.t('api_key_hint_get'));
      return;
    }

    // Custom endpoints have no default URL — without one, requests go nowhere.
    if (ProviderDefaults.needsBaseUrl(_type) && _baseUrlCtrl.text.trim().isEmpty) {
      setState(() => _saveError = L10n.t('custom_base_url_required'));
      return;
    }

    final existing = widget.existing;
    // A new key or address is tried before it is saved. The person may insist: a
    // local server can simply be off right now.
    final newConnection = existing == null || _input != _openedInput;
    if (_canListModels && (newConnection || _modelCtrl.text.trim().isEmpty) && _warnedInput != _input) {
      setState(() => _isSaving = true);
      if (_keyCheck == null) await _checkKey();
      if (!mounted) return;
      setState(() => _isSaving = false);
      final error = _keyCheck?.error;
      if (error != null) {
        setState(() {
          _warnedInput = _input;
          _saveError = '$error ${L10n.t('provider_save_anyway_hint')}';
        });
        return;
      }
    }
    if (_modelCtrl.text.trim().isEmpty) {
      setState(() => _saveError = L10n.t('enter_model_name'));
      return;
    }

    setState(() => _isSaving = true);
    try {
      // Providers are stored keyed by Name. For a NEW provider, ensure the name
      // is unique so a second provider of the same type doesn't silently
      // overwrite the first.
      final desiredName = _nameCtrl.text.trim().isEmpty
          ? (ProviderDefaults.displayNames[_type] ?? _type)
          : _nameCtrl.text.trim();
      // Ensure a unique name (providers are keyed by name on the backend).
      // When editing, exclude this provider's own current name so renaming it
      // doesn't get suffixed — but renaming onto ANOTHER provider's name still
      // gets disambiguated instead of silently overwriting it.
      final finalName = _uniqueName(desiredName, exclude: existing?.name);

      // Trim every free-text field: a stray space/tab pasted into a model id or
      // key silently breaks requests (e.g. an invalid model that stalls the API).
      final models =
          _models.where((m) => m.id != _modelCtrl.text.trim()).toList()..add(
            ConfiguredModel(id: _modelCtrl.text.trim()));
      final config = ProviderConfig(
        type: _type,
        name: finalName,
        apiKey: _apiKeyCtrl.text.trim(),
        baseUrl: _baseUrlCtrl.text.trim(),
        model: _modelCtrl.text.trim(),
        models: models,
        enabled: _enabled,
        contextTokens: int.tryParse(_contextCtrl.text.trim()) ?? 0,
        priority: int.tryParse(_priorityCtrl.text.trim()) ?? existing?.priority ?? 0,
        // Preserve advanced fields the dialog doesn't edit.
        temperature: existing?.temperature ?? 0.7,
        topP: existing?.topP ?? 0.9,
        maxTokens: existing?.maxTokens ?? 0,
        effortLevel: _effortLevel,
      );

      // Called directly (not via providerListProvider.notifier.updateProvider)
      // deliberately: that notifier method catches its own errors and only
      // reports them into errorMessageProvider — a provider nobody may be
      // listening to right now (e.g. opened from the setup wizard, before
      // ChatScreen's listener even exists). Catching it here means a failed
      // save always surfaces in THIS dialog, which is guaranteed visible.
      final api = ref.read(apiClientProvider);
      if (existing != null && existing.name.isNotEmpty && existing.name != finalName) {
        await api.renameProvider(existing.name, config);
        ref.invalidate(orchestraConfigProvider); // these name the provider too
        ref.invalidate(imageConfigProvider);
        ref.invalidate(learningSettingsProvider);
      } else {
        await api.updateProvider(config);
      }
      // Somebody who adds a provider wants to use it. A CLI agent is chosen for
      // one chat only and never becomes everybody's provider.
      var inUse = existing == null && _enabled && !ProviderDefaults.isCLIType(_type);
      if (inUse) {
        try {
          await api.setActiveProvider(finalName);
        } catch (e) {
          inUse = false; // saved all the same; the picker offers it
          debugPrint('provider: could not switch to $finalName: $e');
        }
      }
      ref.invalidate(providerListProvider);
      ref.invalidate(activeProviderTypeProvider);
      widget.onSaved?.call(finalName);
      if (!mounted) return;
      if (newConnection && _enabled && !ProviderDefaults.isCLIType(_type)) {
        unawaited(_tryOut(ProviderScope.containerOf(context, listen: false), config));
      }
      if (finalName != desiredName) {
        // _uniqueName silently disambiguated the name the user actually
        // typed — tell them, so "Claude" quietly becoming "Claude 2" in the
        // provider list isn't a surprise they have to notice on their own.
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('provider_renamed_on_conflict', {'desired': desiredName, 'final': finalName}))),
        );
      }
      if (inUse) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('provider_now_in_use', {'name': finalName, 'model': config.model}))),
        );
      }
      Navigator.of(context).pop(finalName);
    } catch (e) {
      if (mounted) {
        setState(() => _saveError = '${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}');
      }
    } finally {
      if (mounted) setState(() => _isSaving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final isEditing = widget.existing != null;
    final needsKey = ProviderDefaults.needsApiKey(_type);
    final hint = ProviderDefaults.hint(_type);

    return Dialog(
      insetPadding: const EdgeInsets.symmetric(horizontal: 24, vertical: 40),
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 480),
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                // ── Header ──
                Row(
                  children: [
                    Container(
                      width: 40,
                      height: 40,
                      decoration: BoxDecoration(
                        color: MemoTheme.accentMuted,
                        borderRadius: BorderRadius.circular(10),
                      ),
                      child: Center(child: providerLogoWidget(_type, size: 24)),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            isEditing
                                ? L10n.t('configure_provider_title', {'name': widget.existing!.name})
                                : L10n.t('provider_add_title'),
                            style: Theme.of(context).textTheme.titleLarge?.copyWith(
                                  fontWeight: FontWeight.bold,
                                ),
                          ),
                          Text(
                            isEditing
                                ? L10n.t('provider_edit_subtitle')
                                : L10n.t('provider_add_subtitle'),
                            style: TextStyle(fontSize: 12, color: c.textDim),
                          ),
                        ],
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 24),

                if (widget.showSources && !isEditing) ...[
                  ModelSourcesCard(
                    current: ModelSource.apiKey,
                    onOpen: (source) {
                      final navigator = Navigator.of(context);
                      navigator.pop();
                      openModelSource(navigator.context, source);
                    },
                  ),
                  const SizedBox(height: 20),
                ],

                // ── Step 1: provider picker ──
                // A custom rounded, height-constrained, scrollable dialog
                // (_ProviderTypePickerDialog) instead of a native
                // DropdownButtonFormField: with 13 real-logo entries, the
                // stock dropdown menu (a) rendered in the app-level Overlay
                // rather than clipped to this modal, visibly spilling past
                // this dialog's own rounded card when opened near the
                // bottom of a shorter window; (b) used Material's default
                // small/sharp popup corner radius instead of Memo's
                // consistently-rounded shape; (c) prefixed each row with a
                // plain Unicode glyph (○ ◆ ✕ ...) instead of the provider's
                // real logo (providerLogoWidget, already used in this same
                // dialog's own header avatar just above). InputDecorator
                // keeps the identical label/helper-text field look while
                // being tappable instead of a native dropdown.
                InputDecorator(
                  decoration: InputDecoration(
                    labelText: L10n.t('provider_step1'),
                    border: const OutlineInputBorder(),
                    helperText: hint,
                    helperMaxLines: 2,
                    contentPadding:
                        const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
                  ),
                  child: InkWell(
                    onTap: isEditing ? null : () => _pickProviderType(context),
                    child: Row(
                      children: [
                        providerLogoWidget(_type, size: 20),
                        const SizedBox(width: 10),
                        Expanded(
                          child: Text(
                            ProviderDefaults.displayNames[_type] ?? _type,
                            style: const TextStyle(fontSize: 14),
                          ),
                        ),
                        if (!isEditing)
                          Icon(Icons.unfold_more, size: 18, color: c.textDim),
                      ],
                    ),
                  ),
                ),
                const SizedBox(height: 16),

                // ── Step 2: API key (the part that matters) ──
                if (needsKey || ProviderDefaults.needsBaseUrl(_type)) ...[
                  TextField(
                    controller: _apiKeyCtrl,
                    obscureText: _obscureKey,
                    // Not over the comparison above it, which it would scroll away.
                    autofocus: !isEditing && needsKey && !widget.showSources,
                    decoration: InputDecoration(
                      labelText: ProviderDefaults.needsBaseUrl(_type)
                          ? L10n.t('api_key_optional')
                          : L10n.t('api_key_step2'),
                      border: const OutlineInputBorder(),
                      helperText: ProviderDefaults.needsBaseUrl(_type)
                          ? L10n.t('api_key_custom_hint')
                          : L10n.t('api_key_stored'),
                      prefixIcon: const Icon(Icons.key, size: 20),
                      suffixIcon: IconButton(
                        tooltip: _obscureKey ? L10n.t('show_key') : L10n.t('hide_key'),
                        icon: Icon(
                          _obscureKey ? Icons.visibility : Icons.visibility_off,
                          size: 20,
                        ),
                        onPressed: () => setState(() => _obscureKey = !_obscureKey),
                      ),
                    ),
                  ),
                  if (ProviderDefaults.apiKeyUrls[_type] != null)
                    Align(
                      alignment: Alignment.centerLeft,
                      child: TextButton.icon(
                        onPressed: _openKeyUrl,
                        icon: const Icon(Icons.open_in_new, size: 16),
                        label: Text(
                          L10n.t('get_api_key_from', {'name': ProviderDefaults.displayNames[_type] ?? _type}),
                        ),
                        style: TextButton.styleFrom(
                          padding: const EdgeInsets.symmetric(horizontal: 4),
                          visualDensity: VisualDensity.compact,
                        ),
                      ),
                    ),
                  if (_linkError != null) _NoticeBox(_linkError!),
                  const SizedBox(height: 12),
                ] else ...[
                  Container(
                    padding: const EdgeInsets.all(12),
                    decoration: BoxDecoration(
                      color: MemoTheme.green.withValues(alpha: 0.08),
                      borderRadius: BorderRadius.circular(8),
                    ),
                    child: Row(
                      children: [
                        Icon(Icons.computer, size: 18, color: MemoTheme.green),
                        const SizedBox(width: 8),
                        Expanded(
                          child: Text(
                            L10n.t('local_provider_no_key'),
                            style: TextStyle(fontSize: 12, color: c.textSecondary),
                          ),
                        ),
                      ],
                    ),
                  ),
                  const SizedBox(height: 12),
                ],
                if (_checkingKey || _keyCheck != null || _recognisedKey) ...[
                  _buildKeyStatus(context),
                  const SizedBox(height: 12),
                ],

                // ── Custom endpoint: Base URL + label up front (no defaults) ──
                if (ProviderDefaults.needsBaseUrl(_type)) ...[
                  TextField(
                    controller: _baseUrlCtrl,
                    decoration: InputDecoration(
                      labelText: L10n.t('base_url'),
                      border: const OutlineInputBorder(),
                      helperText: _type == 'custom-anthropic'
                          ? L10n.t('base_url_anthropic_hint')
                          : L10n.t('base_url_openai_hint'),
                      prefixIcon: const Icon(Icons.link, size: 20),
                    ),
                  ),
                  const SizedBox(height: 12),
                  // Subscriptions is recognised by its name.
                  if (widget.existing?.name != kSubscriptionsProviderName) ...[
                    TextField(
                      controller: _nameCtrl,
                      decoration: InputDecoration(
                        labelText: L10n.t('display_name'),
                        border: const OutlineInputBorder(),
                        helperText: L10n.t('display_name_helper'),
                      ),
                    ),
                    const SizedBox(height: 12),
                  ],
                ],

                // ── Model (auto-filled, editable) ──
                Row(
                  children: [
                    Expanded(
                      child: TextField(
                        controller: _modelCtrl,
                        decoration: InputDecoration(
                          labelText: ProviderDefaults.needsBaseUrl(_type)
                              ? L10n.t('model_label')
                              : (needsKey ? L10n.t('model_step3') : L10n.t('model_label')),
                          border: const OutlineInputBorder(),
                          helperText: ProviderDefaults.needsBaseUrl(_type)
                              ? L10n.t('model_custom_hint')
                              : _keyCheck?.ok == true
                                  ? L10n.t('model_from_list_hint')
                                  : (ProviderDefaults.defaultModels[_type] ?? '').isEmpty
                                      ? L10n.t('model_after_key_hint')
                                      : L10n.t('model_default_hint'),
                          helperMaxLines: 2,
                        ),
                      ),
                    ),
                    if (ProviderDefaults.hasModelBrowser(_type)) ...[
                      const SizedBox(width: 8),
                      Padding(
                        padding: const EdgeInsets.only(bottom: 20),
                        child: OutlinedButton.icon(
                          onPressed: _openModelBrowser,
                          icon: const Icon(Icons.search, size: 18),
                          label: Text(L10n.t('select')),
                          style: OutlinedButton.styleFrom(
                            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 18),
                          ),
                        ),
                      ),
                    ],
                  ],
                ),
                if (_notice != null) ...[
                  const SizedBox(height: 8),
                  _NoticeBox(_notice!, good: _noticeGood),
                ],
                if (!ProviderDefaults.isCLIType(_type)) ...[
                  const SizedBox(height: 16),
                  Row(
                    children: [
                      Expanded(
                        child: Text(L10n.t('provider_models_title'),
                          style: const TextStyle(fontWeight: FontWeight.w600)),
                      ),
                      TextButton.icon(
                        onPressed: () => setState(() {
                          final id = _modelCtrl.text.trim();
                          if (id.isEmpty) return;
                          if (!_models.any((m) => m.id == id)) {
                            _models.add(ConfiguredModel(id: id));
                          }
                        }),
                        icon: const Icon(Icons.add, size: 16),
                        label: Text(L10n.t('provider_add_model')),
                      ),
                    ],
                  ),
                  Text(
                    L10n.t('provider_models_hint'),
                    style: TextStyle(color: c.textDim, fontSize: 12),
                  ),
                  const SizedBox(height: 8),
                  for (final m in _models)
                    Container(
                      margin: const EdgeInsets.only(bottom: 4),
                      decoration: BoxDecoration(
                        color: c.bgHover,
                        borderRadius: BorderRadius.circular(8),
                      ),
                      child: Row(
                        children: [
                          Expanded(
                            child: InkWell(
                              onTap: () => setState(() => _modelCtrl.text = m.id),
                              child: Padding(
                                padding: const EdgeInsets.symmetric(
                                  horizontal: 12,
                                  vertical: 12,
                                ),
                                child: Text(
                                  m.id,
                                  overflow: TextOverflow.ellipsis,
                                ),
                              ),
                            ),
                          ),
                          IconButton(
                            tooltip: L10n.t('delete'),
                            icon: const Icon(Icons.close, size: 16),
                            onPressed: () => setState(() {
                            _models.remove(m);
                            if(_modelCtrl.text.trim()==m.id) {
                              _modelCtrl.text=_models.firstOrNull?.id ?? '';
                              }
                          }),
                        ),
                    ],
                      ),
                  ),
                ],
                if (ProviderDefaults.hasFreeModelCatalog(_type)) ...[
                  const SizedBox(height: 6),
                  Align(
                    alignment: Alignment.centerLeft,
                    child: TextButton.icon(
                      onPressed: _pickingFreeModel ? null : _pickFreeModelAutomatically,
                      icon: _pickingFreeModel
                          ? const SizedBox(
                              width: 14,
                              height: 14,
                              child: CircularProgressIndicator(strokeWidth: 2),
                            )
                          : Icon(Icons.card_giftcard, size: 16, color: MemoTheme.green),
                      label: Text(
                        L10n.t('pick_free_model'),
                        style: TextStyle(color: MemoTheme.green, fontSize: 12, fontWeight: FontWeight.w600),
                      ),
                      style: TextButton.styleFrom(
                        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
                        minimumSize: Size.zero,
                        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                      ),
                    ),
                  ),
                ],
                const SizedBox(height: 16),

                // ── Test connection ──
                Row(
                  children: [
                    OutlinedButton.icon(
                      onPressed: _testing ? null : _testConnection,
                      icon: _testing
                          ? const SizedBox(
                              width: 16,
                              height: 16,
                              child: CircularProgressIndicator(strokeWidth: 2),
                            )
                          : const Icon(Icons.wifi_find, size: 18),
                      label: Text(L10n.t('test_connection')),
                    ),
                    if (_testResult != null) ...[
                      const SizedBox(width: 12),
                      Icon(
                        _testResult! ? Icons.check_circle : Icons.error,
                        size: 18,
                        color: _testResult! ? MemoTheme.green : MemoTheme.red,
                      ),
                      const SizedBox(width: 4),
                      Text(
                        _testResult! ? L10n.t('test_passed') : L10n.t('test_failed'),
                        style: TextStyle(
                          color: _testResult! ? MemoTheme.green : MemoTheme.red,
                        ),
                      ),
                    ],
                  ],
                ),
                if (_testError != null) ...[
                  const SizedBox(height: 8),
                  _NoticeBox(_testError!),
                ],
                const SizedBox(height: 8),

                // ── Advanced (collapsed) ──
                Theme(
                  data: Theme.of(context).copyWith(dividerColor: Colors.transparent),
                  child: ExpansionTile(
                    tilePadding: EdgeInsets.zero,
                    childrenPadding: const EdgeInsets.only(top: 4, bottom: 8),
                    initiallyExpanded: _showAdvanced,
                    onExpansionChanged: (v) => setState(() => _showAdvanced = v),
                    title: Text(
                      L10n.t('advanced_settings'),
                      style: TextStyle(fontSize: 13, color: c.textDim, fontWeight: FontWeight.w500),
                    ),
                    children: [
                      // For custom providers these two live in the main flow
                      // (above) since they're required, so don't duplicate them.
                      if (!ProviderDefaults.needsBaseUrl(_type)) ...[
                        TextField(
                          controller: _nameCtrl,
                          decoration: InputDecoration(
                            labelText: L10n.t('display_name'),
                            border: const OutlineInputBorder(),
                            helperText: L10n.t('display_name_helper_dup'),
                          ),
                        ),
                        const SizedBox(height: 12),
                        TextField(
                          controller: _baseUrlCtrl,
                          decoration: InputDecoration(
                            labelText: L10n.t('base_url'),
                            border: const OutlineInputBorder(),
                            helperText: L10n.t('base_url_default_hint'),
                          ),
                        ),
                        const SizedBox(height: 12),
                      ],
                      TextField(
                        controller: _contextCtrl,
                        keyboardType: TextInputType.number,
                        inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                        decoration: InputDecoration(
                          labelText: L10n.t('context_window_label'),
                          border: const OutlineInputBorder(),
                          helperText: L10n.t('context_window_hint'),
                        ),
                      ),
                      const SizedBox(height: 12),
                      TextField(
                        controller: _priorityCtrl,
                        keyboardType: TextInputType.number,
                        inputFormatters: [FilteringTextInputFormatter.digitsOnly],
                        decoration: InputDecoration(
                          labelText: L10n.t('priority_label'),
                          border: const OutlineInputBorder(),
                          helperText: L10n.t('priority_hint'),
                        ),
                      ),
                      // Reasoning effort — only shown when this provider
                      // type actually has one, discovered live against the
                      // exact model configured (openrouter/claude/gemini/
                      // ollama — see MemoApiClient.getEffortLevels; every
                      // other type has no known capability signal at all
                      // and never shows this section). All four depend on
                      // the chosen model, so they share a manual-refresh
                      // affordance instead of a per-keystroke network call.
                      if (_loadingEffortLevels || _availableEffortLevels.isNotEmpty) ...[
                        const SizedBox(height: 12),
                        Row(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Expanded(
                              child: DropdownButtonFormField<String>(
                                initialValue: _availableEffortLevels.contains(_effortLevel)
                                    ? _effortLevel
                                    : null,
                                decoration: InputDecoration(
                                  labelText: L10n.t('effort_level_label'),
                                  border: const OutlineInputBorder(),
                                  helperText: L10n.t('effort_level_hint'),
                                  helperMaxLines: 3,
                                ),
                                items: [
                                  DropdownMenuItem(
                                    value: null,
                                    child: Text(L10n.t('effort_level_default')),
                                  ),
                                  ..._availableEffortLevels.map(
                                    (level) => DropdownMenuItem(value: level, child: Text(level)),
                                  ),
                                ],
                                onChanged: (v) => setState(() => _effortLevel = v ?? ''),
                              ),
                            ),
                            if (_effortLevelsAreModelDependent) ...[
                              const SizedBox(width: 8),
                              IconButton(
                                tooltip: L10n.t('effort_level_refresh'),
                                icon: _loadingEffortLevels
                                    ? const SizedBox(
                                        width: 16,
                                        height: 16,
                                        child: CircularProgressIndicator(strokeWidth: 2),
                                      )
                                    : const Icon(Icons.refresh, size: 20),
                                onPressed: _loadingEffortLevels ? null : _loadEffortLevels,
                              ),
                            ],
                          ],
                        ),
                      ],
                    ],
                  ),
                ),

                // ── Enable toggle ──
                SwitchListTile(
                  title: Text(L10n.t('enable_provider')),
                  subtitle: Text(
                    !_enabled
                        ? L10n.t('provider_disabled_sub')
                        : isEditing || ProviderDefaults.isCLIType(_type)
                            ? L10n.t('provider_enabled_sub')
                            : L10n.t('provider_enabled_sub_new'),
                    style: TextStyle(fontSize: 12, color: c.textDim),
                  ),
                  value: _enabled,
                  contentPadding: EdgeInsets.zero,
                  onChanged: (v) => setState(() => _enabled = v),
                ),
                const SizedBox(height: 12),

                if (_saveError != null) ...[
                  _NoticeBox(_saveError!),
                  const SizedBox(height: 12),
                ],

                // ── Actions ──
                Row(
                  mainAxisAlignment: MainAxisAlignment.end,
                  children: [
                    TextButton(
                      onPressed: () => Navigator.of(context).pop(),
                      child: Text(L10n.t('cancel')),
                    ),
                    const SizedBox(width: 8),
                    FilledButton(
                      onPressed: _isSaving ? null : _save,
                      child: _isSaving
                          ? const SizedBox(
                              width: 16,
                              height: 16,
                              child: CircularProgressIndicator(strokeWidth: 2),
                            )
                          : Text(L10n.t(_warnedInput == _input ? 'provider_save_anyway' : 'save')),
                    ),
                  ],
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  /// What the check of the key found out, right under the key.
  Widget _buildKeyStatus(BuildContext context) {
    final c = MemoTheme.of(context);
    final check = _keyCheck;
    Widget? icon;
    String? text;
    Color color = c.textDim;
    if (_checkingKey) {
      icon = const SizedBox(width: 14, height: 14, child: CircularProgressIndicator(strokeWidth: 2));
      text = L10n.t('key_checking');
    } else if (check != null && !check.ok) {
      color = MemoTheme.red;
      icon = Icon(Icons.error_outline, size: 16, color: color);
      text = check.error;
    } else if (check != null) {
      color = MemoTheme.green;
      icon = Icon(Icons.check_circle, size: 16, color: color);
      final count = {'count': '${check.models.length}'};
      text = check.models.isEmpty
          ? L10n.t('key_no_models')
          : check.proven
              ? L10n.t('key_works', count)
              : L10n.t('key_models_found', count);
    }
    return Semantics(
      liveRegion: true,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (_recognisedKey)
            Padding(
              padding: const EdgeInsets.only(bottom: 4),
              child: Text(
                L10n.t('key_recognised', {'name': ProviderDefaults.displayNames[_type] ?? _type}),
                style: TextStyle(fontSize: 12, color: c.textSecondary),
              ),
            ),
          if (text != null)
            Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                if (icon != null) ...[icon, const SizedBox(width: 8)],
                Expanded(child: Text(text, style: TextStyle(fontSize: 12, color: color))),
              ],
            ),
        ],
      ),
    );
  }
}

class _NoticeBox extends StatelessWidget {
  final String text;
  final bool good;
  const _NoticeBox(this.text, {this.good = false});

  @override
  Widget build(BuildContext context) {
    final color = good ? MemoTheme.green : MemoTheme.red;
    return Container(
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.08),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(
            good ? Icons.check_circle_outline : Icons.error_outline,
            size: 16,
            color: color,
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Text(text, style: TextStyle(fontSize: 12, color: color)),
          ),
        ],
      ),
    );
  }
}

// ─── Rich (pricing/free-aware) Model Browser Dialog ────────────
// Shared by OpenRouter and Kilo Code — both APIs shape their /models
// response closely enough (id/name/context_length/pricing/is_free) to
// reuse this one dialog rather than duplicating it per provider.

class _ModelBrowserDialog extends StatefulWidget {
  final List<Map<String, dynamic>> models;
  final String title;
  const _ModelBrowserDialog({required this.models, required this.title});

  @override
  State<_ModelBrowserDialog> createState() => _ModelBrowserDialogState();
}

class _ModelBrowserDialogState extends State<_ModelBrowserDialog> {
  late List<Map<String, dynamic>> _filtered;
  final _searchCtrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _filtered = List.from(widget.models);
    _filtered.sort((a, b) {
      final af = (a['is_free'] as bool?) ?? false;
      final bf = (b['is_free'] as bool?) ?? false;
      if (af != bf) return af ? -1 : 1;
      return ((a['name'] as String?) ?? '').compareTo((b['name'] as String?) ?? '');
    });
  }

  @override
  void dispose() {
    _searchCtrl.dispose();
    super.dispose();
  }

  void _filter(String q) {
    final query = q.toLowerCase();
    setState(() {
      if (query.isEmpty) {
        _filtered = List.from(widget.models);
      } else {
        _filtered = widget.models.where((m) {
          final id = ((m['id'] as String?) ?? '').toLowerCase();
          final name = ((m['name'] as String?) ?? '').toLowerCase();
          return id.contains(query) || name.contains(query);
        }).toList();
      }
      _filtered.sort((a, b) {
        final af = (a['is_free'] as bool?) ?? false;
        final bf = (b['is_free'] as bool?) ?? false;
        if (af != bf) return af ? -1 : 1;
        return ((a['name'] as String?) ?? '').compareTo((b['name'] as String?) ?? '');
      });
    });
  }

  // isFree is authoritative — pass it rather than inferring "free" from
  // price==0. OpenCode Zen's catalog carries no numeric price at all (every
  // model's prompt_price is 0.0 from the backend, see fetchOpenCodeZenModels'
  // doc comment); its real free/paid signal is the "-free" id suffix, in
  // is_free. Reading price==0 as "free" for that provider mislabeled every
  // genuinely paid OpenCode Zen model as "Free" in this subtitle, while its
  // own leading icon (driven by is_free) correctly showed the paid/orange
  // warning icon right next to that text — the two contradicted each other
  // for every paid model in the list.
  String _priceStr(double p, bool isFree) {
    if (isFree) return L10n.t('free');
    if (p <= 0) return L10n.t('price_unknown');
    if (p < 0.000001) return '\$${p.toStringAsExponential(1)}/tkn';
    return '\$${p.toStringAsFixed(7)}/tkn';
  }

  String _contextStr(int? ctx) {
    if (ctx == null || ctx == 0) return '';
    if (ctx >= 1000000) return '${(ctx / 1000).toStringAsFixed(0)}K';
    if (ctx >= 1000) return '${(ctx ~/ 1000)}K';
    return '$ctx';
  }

  @override
  Widget build(BuildContext context) {
    return Dialog(
      insetPadding: const EdgeInsets.symmetric(horizontal: 32, vertical: 24),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Container(
            padding: const EdgeInsets.fromLTRB(20, 16, 20, 8),
            child: Row(
              children: [
                const Icon(Icons.model_training, size: 20),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    widget.title,
                    style: const TextStyle(fontSize: 16, fontWeight: FontWeight.w600),
                  ),
                ),
                Text(
                  L10n.t('model_count', {'count': '${widget.models.length}'}),
                  style: TextStyle(fontSize: 12, color: Colors.grey[500]),
                ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 20),
            child: TextField(
              controller: _searchCtrl,
              decoration: InputDecoration(
                hintText: L10n.t('model_search'),
                prefixIcon: const Icon(Icons.search, size: 20),
                isDense: true,
                contentPadding: const EdgeInsets.symmetric(vertical: 8),
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(8),
                ),
              ),
              onChanged: _filter,
            ),
          ),
          const SizedBox(height: 8),
          Flexible(
            child: ListView.builder(
              shrinkWrap: true,
              itemCount: _filtered.length,
              padding: const EdgeInsets.symmetric(horizontal: 12),
              itemBuilder: (ctx, i) {
                final m = _filtered[i];
                final id = (m['id'] as String?) ?? '';
                final name = (m['name'] as String?) ?? id;
                final isFree = (m['is_free'] as bool?) ?? false;
                final promptPrice = (m['prompt_price'] as num?)?.toDouble() ?? 0;
                final ctxLen = m['context_length'] as int?;

                return Card(
                  margin: const EdgeInsets.only(bottom: 4),
                  child: ListTile(
                    dense: true,
                    leading: Icon(
                      isFree ? Icons.check_circle : Icons.monetization_on,
                      size: 18,
                      color: isFree ? MemoTheme.green : MemoTheme.warningOrange,
                    ),
                    title: Text(
                      id,
                      style: const TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w500,
                        fontFamily: MemoTheme.monoFont,
                      ),
                    ),
                    subtitle: Text(
                      [
                        if (name != id) name,
                        if (ctxLen != null && ctxLen > 0) _contextStr(ctxLen),
                        _priceStr(promptPrice, isFree),
                      ].join(' · '),
                      style: TextStyle(fontSize: 11, color: Colors.grey[500]),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                    trailing: const Icon(Icons.arrow_forward_ios, size: 14),
                    onTap: () => Navigator.of(context).pop(id),
                  ),
                );
              },
            ),
          ),
          Container(
            padding: const EdgeInsets.fromLTRB(20, 8, 20, 12),
            child: Row(
              children: [
                Text(
                  L10n.t('free_paid_legend'),
                  style: TextStyle(fontSize: 11, color: Colors.grey[500]),
                ),
                const Spacer(),
                TextButton(
                  onPressed: () => Navigator.of(context).pop(),
                  child: Text(L10n.t('cancel')),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

// ─── Generic Model Browser Dialog (plain OpenAI-compatible /models) ────

class _SimpleModelBrowserDialog extends StatefulWidget {
  final String title;
  final List<String> models;
  const _SimpleModelBrowserDialog({required this.title, required this.models});

  @override
  State<_SimpleModelBrowserDialog> createState() => _SimpleModelBrowserDialogState();
}

class _SimpleModelBrowserDialogState extends State<_SimpleModelBrowserDialog> {
  late List<String> _filtered;
  final _searchCtrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    _filtered = List.from(widget.models)..sort();
  }

  @override
  void dispose() {
    _searchCtrl.dispose();
    super.dispose();
  }

  void _filter(String q) {
    final query = q.toLowerCase();
    setState(() {
      _filtered = (query.isEmpty
          ? List<String>.from(widget.models)
          : widget.models.where((m) => m.toLowerCase().contains(query)).toList())
        ..sort();
    });
  }

  @override
  Widget build(BuildContext context) {
    return Dialog(
      insetPadding: const EdgeInsets.symmetric(horizontal: 32, vertical: 24),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Container(
            padding: const EdgeInsets.fromLTRB(20, 16, 20, 8),
            child: Row(
              children: [
                const Icon(Icons.model_training, size: 20),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    widget.title,
                    style: const TextStyle(fontSize: 16, fontWeight: FontWeight.w600),
                  ),
                ),
                Text(
                  L10n.t('model_count', {'count': '${widget.models.length}'}),
                  style: TextStyle(fontSize: 12, color: Colors.grey[500]),
                ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 20),
            child: TextField(
              controller: _searchCtrl,
              decoration: InputDecoration(
                hintText: L10n.t('model_search'),
                prefixIcon: const Icon(Icons.search, size: 20),
                isDense: true,
                contentPadding: const EdgeInsets.symmetric(vertical: 8),
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(8),
                ),
              ),
              onChanged: _filter,
            ),
          ),
          const SizedBox(height: 8),
          Flexible(
            child: _filtered.isEmpty
                ? Padding(
                    padding: const EdgeInsets.symmetric(vertical: 24),
                    child: Text(L10n.t('model_not_found')),
                  )
                : ListView.builder(
                    shrinkWrap: true,
                    itemCount: _filtered.length,
                    padding: const EdgeInsets.symmetric(horizontal: 12),
                    itemBuilder: (ctx, i) {
                      final id = _filtered[i];
                      return Card(
                        margin: const EdgeInsets.only(bottom: 4),
                        child: ListTile(
                          dense: true,
                          title: Text(
                            id,
                            style: const TextStyle(
                              fontSize: 13,
                              fontWeight: FontWeight.w500,
                              fontFamily: MemoTheme.monoFont,
                            ),
                          ),
                          trailing: const Icon(Icons.arrow_forward_ios, size: 14),
                          onTap: () => Navigator.of(context).pop(id),
                        ),
                      );
                    },
                  ),
          ),
          Container(
            padding: const EdgeInsets.fromLTRB(20, 8, 20, 12),
            child: Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: [
                TextButton(
                  onPressed: () => Navigator.of(context).pop(),
                  child: Text(L10n.t('cancel')),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

// ─── Provider Type Picker Dialog ────────────────────────────────
// Replaces the old DropdownButtonFormField provider picker — see Step 1's
// own comment above (in _ProviderConfigDialogState.build) for exactly why:
// overflow past this app's modal bounds, mismatched corner radius, and
// plain-glyph rows instead of real logos. Height-capped and internally
// scrollable so it can never grow past the screen regardless of how many
// provider types exist, and shares this app's own rounded Dialog shape
// (MemoTheme.radiusLg) instead of Material's small default popup radius.

/// A section-header row in [_ProviderTypePickerDialog]'s list — distinct
/// from a provider type (also represented as a plain String) so
/// itemBuilder can tell the two apart in the mixed List<Object> _rows()
/// returns.
class _PickerHeader {
  final String label;
  const _PickerHeader(this.label);
}

class _ProviderTypePickerDialog extends StatelessWidget {
  final List<String> types;
  final String current;
  const _ProviderTypePickerDialog({required this.types, required this.current});

  /// Builds one flat row list for the ListView: section-header strings
  /// interleaved with the provider types under them. Free-tier providers
  /// (ProviderDefaults.hasGenuineFreeTier) are grouped first under their own
  /// header so someone who has no idea what "OpenRouter" or "model ID"
  /// means can still tell, from the very first screen, which options cost
  /// nothing to try — without hiding or otherwise deprioritizing the paid
  /// ones, which keep their original relative order in the second group.
  List<Object> _rows() {
    final free = types.where(ProviderDefaults.hasGenuineFreeTier).toList();
    final other = types.where((t) => !ProviderDefaults.hasGenuineFreeTier(t)).toList();
    return [
      if (free.isNotEmpty) _PickerHeader(L10n.t('provider_free_section_title')),
      ...free,
      if (other.isNotEmpty) _PickerHeader(L10n.t('provider_other_section_title')),
      ...other,
    ];
  }

  @override
  Widget build(BuildContext context) {
    final screenHeight = MediaQuery.of(context).size.height;
    final rows = _rows();

    return Dialog(
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
      ),
      insetPadding: const EdgeInsets.symmetric(horizontal: 32, vertical: 24),
      child: ConstrainedBox(
        // Capped relative to the actual viewport, not a fixed pixel count —
        // this is exactly what a native dropdown menu should have done and
        // didn't: guaranteed to always fit on screen, scrolling internally
        // once the list is taller than the cap, never spilling past the
        // window like the widget this replaces did.
        constraints: BoxConstraints(
          maxWidth: 360,
          maxHeight: (screenHeight * 0.6).clamp(280.0, 480.0),
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 16, 20, 8),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      L10n.t('provider_step1'),
                      style: const TextStyle(fontSize: 16, fontWeight: FontWeight.w600),
                    ),
                  ),
                  IconButton(
                    icon: const Icon(Icons.close, size: 18),
                    onPressed: () => Navigator.of(context).pop(),
                    visualDensity: VisualDensity.compact,
                  ),
                ],
              ),
            ),
            const Divider(height: 1),
            Flexible(
              child: ListView.builder(
                shrinkWrap: true,
                padding: const EdgeInsets.symmetric(vertical: 8),
                itemCount: rows.length,
                itemBuilder: (ctx, i) {
                  final row = rows[i];
                  if (row is _PickerHeader) {
                    return Padding(
                      padding: EdgeInsets.fromLTRB(16, i == 0 ? 4 : 16, 16, 6),
                      child: Text(
                        row.label,
                        style: TextStyle(
                          fontSize: 11,
                          fontWeight: FontWeight.w600,
                          letterSpacing: 0.4,
                          color: MemoTheme.of(context).textDim,
                        ),
                      ),
                    );
                  }
                  final t = row as String;
                  final isSelected = t == current;
                  final isFree = ProviderDefaults.hasGenuineFreeTier(t);
                  return ListTile(
                    dense: true,
                    leading: providerLogoWidget(t, size: 22),
                    title: Text(
                      ProviderDefaults.displayNames[t] ?? t,
                      style: TextStyle(
                        fontSize: 14,
                        fontWeight: isSelected ? FontWeight.w600 : FontWeight.normal,
                      ),
                    ),
                    trailing: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        if (isFree) ...[
                          Container(
                            padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
                            decoration: BoxDecoration(
                              color: MemoTheme.green.withValues(alpha: 0.12),
                              borderRadius: BorderRadius.circular(6),
                            ),
                            child: Text(
                              L10n.t('provider_free_badge'),
                              style: TextStyle(fontSize: 10, fontWeight: FontWeight.w600, color: MemoTheme.green),
                            ),
                          ),
                          const SizedBox(width: 6),
                        ],
                        if (isSelected) Icon(Icons.check, size: 18, color: MemoTheme.accent),
                      ],
                    ),
                    selected: isSelected,
                    selectedTileColor: MemoTheme.accentMuted,
                    onTap: () => Navigator.of(context).pop(t),
                  );
                },
              ),
            ),
          ],
        ),
      ),
    );
  }
}
