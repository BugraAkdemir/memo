import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/orchestra_config.dart';
import '../models/provider_config.dart';
import '../providers/chat_provider.dart';
import '../providers/orchestra_provider.dart';
import '../providers/settings_provider.dart';
import 'orchestra_config_dialog.dart';

const _explainedPref = 'memo_orchestra_explained';

enum _Answer { turnOn, settings }

/// Switches Orchestra. The first time, it says what Orchestra does and that every
/// message makes several model calls; without usable models it leads to the
/// settings. Turning it off is instant. Both can be undone.
Future<void> switchOrchestra(BuildContext context, WidgetRef ref, {required bool on}) async {
  final notifier = ref.read(orchestraConfigProvider.notifier);
  if (on) {
    final prefs = ref.read(prefsProvider);
    final OrchestraConfig config;
    final List<ProviderConfig> providers;
    try {
      final api = ref.read(apiClientProvider);
      config = await api.getOrchestraConfig();
      providers = await api.getProviders();
    } catch (e) {
      if (context.mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(
          content: Text(L10n.t('orchestra_enable_failed', {'e': FriendlyError.describeGeneric(e)})),
        ));
      }
      return;
    }
    if (!context.mounted) return;
    final ready = config.isReady(providers);
    if (!ready || prefs.getBool(_explainedPref) != true) {
      final answer = await _explain(context, ready: ready);
      if (answer == null) return;
      await prefs.setBool(_explainedPref, true);
      if (!context.mounted) return;
      if (answer == _Answer.settings) {
        await showDialog<void>(
          context: context,
          builder: (_) => const OrchestraConfigDialog(startEnabled: true),
        );
        return;
      }
    }
  }
  if (!await notifier.toggle(on) || !context.mounted) return;
  ScaffoldMessenger.of(context)
    ..hideCurrentSnackBar()
    ..showSnackBar(SnackBar(
      content: Text(L10n.t(on ? 'orchestra_on_note' : 'orchestra_off_note')),
      duration: const Duration(seconds: 6),
      persist: false,
      action: SnackBarAction(
        label: L10n.t('chat_undo'),
        textColor: MemoTheme.accent,
        onPressed: () => notifier.toggle(!on),
      ),
    ));
}

Future<_Answer?> _explain(BuildContext context, {required bool ready}) => showDialog<_Answer>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('orchestra_explain_title')),
        content: Text([
          L10n.t('orchestra_explain_body'),
          if (!ready) L10n.t('orchestra_explain_setup'),
        ].join('\n\n')),
        scrollable: true,
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(),
            child: Text(L10n.t('cancel')),
          ),
          if (ready)
            TextButton(
              onPressed: () => Navigator.of(ctx).pop(_Answer.settings),
              child: Text(L10n.t('settings')),
            ),
          FilledButton(
            key: const Key('orchestra_explain_go'),
            onPressed: () => Navigator.of(ctx).pop(ready ? _Answer.turnOn : _Answer.settings),
            child: Text(L10n.t(ready ? 'orchestra_turn_on' : 'orchestra_choose_models')),
          ),
        ],
      ),
    );

/// Somebody picked [model] while Orchestra is on: its own models would go on
/// answering. Offers to turn it off; true when it stays on.
Future<bool> orchestraStaysOn(BuildContext context, WidgetRef ref, String model) async {
  if (ref.read(orchestraConfigProvider).valueOrNull?.enabled != true) return false;
  final notifier = ref.read(orchestraConfigProvider.notifier);
  final off = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(L10n.t('orchestra_model_title')),
      content: Text(L10n.t('orchestra_model_body', {'name': model})),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(ctx).pop(false),
          child: Text(L10n.t('orchestra_model_keep')),
        ),
        FilledButton(
          key: const Key('orchestra_model_off'),
          onPressed: () => Navigator.of(ctx).pop(true),
          child: Text(L10n.t('orchestra_model_off')),
        ),
      ],
    ),
  );
  return off != true || !await notifier.toggle(false);
}
