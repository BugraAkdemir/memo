import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/engine_install.dart';
import '../providers/models_provider.dart';
import '../providers/provider_provider.dart';
import '../providers/settings_provider.dart';
import 'settings_dialog.dart';

const _dismissedKey = 'engine_prompt_dismissed';

/// The person said "not now": the prompt does not come back. The engine can be
/// installed in Settings at any time.
final enginePromptDismissedProvider = StateProvider<bool>(
  (ref) => ref.read(prefsProvider).getBool(_dismissedKey) ?? false,
);

/// Offers to install the engine when local models cannot run without it. Never
/// shown to somebody who chats through an API key or a subscription, and never a
/// dead end: it can always be closed.
class LlamaInstallerOverlay extends ConsumerWidget {
  const LlamaInstallerOverlay({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    // Don't show llama installer until setup wizard is complete
    if (!ref.watch(setupCompleteProvider)) return const SizedBox.shrink();
    // Only a clear "no" counts; loading and an unreachable backend do not.
    if (ref.watch(llamaInstalledProvider).valueOrNull != false) {
      return const SizedBox.shrink();
    }
    // Null until it is known.
    final provider = ref.watch(activeProviderTypeProvider).valueOrNull;
    if (provider == null || provider.isNotEmpty) return const SizedBox.shrink();
    if (ref.watch(enginePromptDismissedProvider)) return const SizedBox.shrink();
    return const _InstallerScreen();
  }
}

class _InstallerScreen extends ConsumerWidget {
  const _InstallerScreen();

  void _dismiss(WidgetRef ref) {
    ref.read(prefsProvider).setBool(_dismissedKey, true);
    ref.read(enginePromptDismissedProvider.notifier).state = true;
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final gpu = ref.watch(gpuInfoProvider).valueOrNull;
    final hasGpu = gpu?.hasGpu ?? false;
    final status = ref.watch(engineInstallProvider);
    final shape = RoundedRectangleBorder(
      borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
    );

    return Container(
      color: c.bgApp.withValues(alpha: 0.95),
      child: Center(
        child: SingleChildScrollView(
          padding: const EdgeInsets.all(16),
          child: Container(
            constraints: const BoxConstraints(maxWidth: 400),
            padding: const EdgeInsets.all(28),
            decoration: BoxDecoration(
              color: c.bgPanel,
              borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
              border: Border.all(color: c.borderSoft),
              boxShadow: [
                BoxShadow(
                  color: Colors.black.withValues(alpha: 0.2),
                  blurRadius: 20,
                  offset: const Offset(0, 10),
                ),
              ],
            ),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Center(
                  child: Container(
                    width: 64,
                    height: 64,
                    decoration: BoxDecoration(
                      color: MemoTheme.accentPale,
                      shape: BoxShape.circle,
                    ),
                    child: Icon(Icons.memory, size: 32, color: MemoTheme.accent),
                  ),
                ),
                const SizedBox(height: 20),
                Text(
                  L10n.t('llama_missing_title'),
                  textAlign: TextAlign.center,
                  style: TextStyle(
                    fontSize: 20,
                    fontWeight: FontWeight.bold,
                    color: c.textMain,
                  ),
                ),
                const SizedBox(height: 12),
                Text(
                  hasGpu
                      ? L10n.t('llama_missing_desc_gpu', {'gpu': gpu!.name})
                      : L10n.t('llama_missing_desc_cpu'),
                  textAlign: TextAlign.center,
                  style: TextStyle(color: c.textDim, height: 1.5),
                ),
                const SizedBox(height: 24),
                if (status.running)
                  EngineInstallProgress(status: status)
                else ...[
                  if (status.error.isNotEmpty)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 16),
                      child: Text(
                        status.error,
                        style: TextStyle(color: MemoTheme.red, fontSize: 12),
                        textAlign: TextAlign.center,
                      ),
                    ),
                  FilledButton(
                    key: const Key('engine_install'),
                    onPressed: () =>
                        ref.read(engineInstallProvider.notifier).start(),
                    style: FilledButton.styleFrom(
                      minimumSize: const Size(0, 44),
                      shape: shape,
                    ),
                    child: Text(
                      L10n.t(status.error.isEmpty ? 'llama_install' : 'retry'),
                    ),
                  ),
                ],
                const SizedBox(height: 10),
                OutlinedButton(
                  key: const Key('engine_use_provider'),
                  onPressed: () {
                    _dismiss(ref);
                    showDialog(
                      context: context,
                      builder: (_) => const SettingsDialog(
                        initialTab: SettingsDialog.providersTabIndex,
                      ),
                    );
                  },
                  style: OutlinedButton.styleFrom(
                    minimumSize: const Size(0, 40),
                    foregroundColor: c.textMain,
                    side: BorderSide(color: c.borderSoft),
                    shape: shape,
                  ),
                  child: Text(
                    L10n.t('engine_use_provider'),
                    textAlign: TextAlign.center,
                  ),
                ),
                const SizedBox(height: 4),
                TextButton(
                  key: const Key('engine_not_now'),
                  onPressed: () => _dismiss(ref),
                  style: TextButton.styleFrom(foregroundColor: c.textDim),
                  child: Text(L10n.t('skip'), textAlign: TextAlign.center),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// What the running installation is doing, and how much of it is done.
class EngineInstallProgress extends StatelessWidget {
  final EngineInstallStatus status;
  const EngineInstallProgress({super.key, required this.status});

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final downloading = status.step == 'download';
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        ClipRRect(
          borderRadius: BorderRadius.circular(999),
          child: LinearProgressIndicator(
            value: downloading && status.percent > 0
                ? status.percent / 100
                : null,
            minHeight: 6,
            backgroundColor: c.bgElement,
            color: MemoTheme.accent,
          ),
        ),
        const SizedBox(height: 8),
        Text(
          switch (status.step) {
            'build' => L10n.t('engine_step_build'),
            'install' => L10n.t('engine_step_install'),
            _ => L10n.t('engine_step_download', {
              'percent': '${status.percent}',
            }),
          },
          textAlign: TextAlign.center,
          style: TextStyle(fontSize: 12, color: c.textMuted),
        ),
      ],
    );
  }
}
