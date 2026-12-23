import '../core/l10n.dart';
import 'orchestra_config.dart';
import 'provider_config.dart';
import 'provider_models.dart';

/// Where what the person writes goes to be answered.
class WordsDestination {
  /// Who receives it, in the order in which they are asked.
  final List<String> vendors;

  /// Auto Route: decided anew for every message.
  final bool varies;

  const WordsDestination.here()
      : vendors = const [],
        varies = false;
  const WordsDestination.sentTo(this.vendors) : varies = false;
  const WordsDestination.perMessage()
      : vendors = const [],
        varies = true;

  bool get staysHere => vendors.isEmpty && !varies;
}

/// The company behind a provider type, '' when the type does not tell.
String vendorOfProviderType(String type) => switch (type) {
      'openai' || 'codex-cli' || 'web-chatgpt' => 'OpenAI',
      'claude' || 'claude-code-cli' || 'web-claude' => 'Anthropic',
      'gemini' => 'Google',
      'grok' => 'xAI',
      'groq' => 'Groq',
      'openrouter' => 'OpenRouter',
      'opencode-zen' || 'opencode-go' => 'OpenCode',
      'kilo' => 'Kilo Code',
      'cline' => 'Cline',
      _ => '',
    };

/// The company behind a Subscriptions account (the owner the sidecar reports).
String vendorOfSubscription(String ownedBy) => switch (ownedBy) {
      'antigravity' => 'Google',
      'claude' => 'Anthropic',
      'codex' || 'openai' => 'OpenAI',
      _ => vendorLabel(ownedBy),
    };

/// Who receives what is sent to [p], null when it stays on this computer.
String? _receiver(ProviderConfig p, String subscriptionVendor) {
  if (p.onThisComputer) return null;
  if (p.name == kSubscriptionsProviderName) {
    return subscriptionVendor.isEmpty
        ? L10n.t('dest_subscription_vendor')
        : subscriptionVendor;
  }
  final vendor = vendorOfProviderType(p.type);
  if (vendor.isNotEmpty) return vendor;
  final host = Uri.tryParse(p.baseUrl ?? '')?.host ?? '';
  const here = {'', 'localhost', '127.0.0.1', '::1'};
  // An Ollama on this computer that passes a cloud model on.
  return here.contains(host) ? p.name : host;
}

/// Works out who answers, in the backend's own order: the chat's CLI agent,
/// Orchestra, the provider in use, the local model.
WordsDestination wordsDestination({
  required List<ProviderConfig> providers,
  required String activeProvider,
  String cliType = '',
  OrchestraConfig? orchestra,
  bool localModelHere = true,
  String subscriptionVendor = '',
}) {
  if (cliType.isNotEmpty) {
    final vendor = vendorOfProviderType(cliType);
    return WordsDestination.sentTo([vendor.isEmpty ? cliType : vendor]);
  }

  String? receiverOf(String name, String subscriptionVendor) {
    if (name.isEmpty || name == 'local') {
      return localModelHere ? null : L10n.t('dest_other_computer');
    }
    // Orchestra files from before providers had names carry a type instead.
    final match = providers.where((p) => p.name == name).firstOrNull ??
        providers.where((p) => p.type == name).firstOrNull;
    if (match != null) return _receiver(match, subscriptionVendor);
    final vendor = vendorOfProviderType(name);
    return vendor.isEmpty ? name : vendor;
  }

  if (orchestra != null && orchestra.enabled) {
    final vendors = <String>{};
    for (final name in [
      orchestra.chiefType,
      for (final role in orchestra.roles)
        if (role.enabled && role.modelType.isNotEmpty) role.modelType,
    ]) {
      final receiver = receiverOf(name, '');
      if (receiver != null) vendors.add(receiver);
    }
    return vendors.isEmpty
        ? const WordsDestination.here()
        : WordsDestination.sentTo(vendors.toList());
  }
  if (activeProvider == kAutoRouteProviderName) {
    return const WordsDestination.perMessage();
  }
  final receiver = receiverOf(activeProvider, subscriptionVendor);
  return receiver == null
      ? const WordsDestination.here()
      : WordsDestination.sentTo([receiver]);
}
