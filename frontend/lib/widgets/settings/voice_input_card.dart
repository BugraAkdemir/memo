import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/voice_input.dart';
import '../../providers/settings_provider.dart';
import '../error_retry.dart';

/// Settings → General → Features: voice input on this computer. The first time it
/// is switched on its speech model is downloaded; the card says so beforehand,
/// shows how far that is, and why it stayed off when it did.
class VoiceInputCard extends ConsumerWidget {
  const VoiceInputCard({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final c = MemoTheme.of(context);
    final enabledAsync = ref.watch(whisperEnabledProvider);
    final status =
        ref.watch(voiceInputStatusProvider) ?? const VoiceInputStatus();
    return Container(
      padding: const EdgeInsets.all(16),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      child: enabledAsync.when(
        loading: () => const SizedBox(
          height: 24,
          child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
        ),
        error: (e, _) => ErrorRetryLine(
          error: e,
          onRetry: () => ref.invalidate(whisperEnabledProvider),
        ),
        data: (enabled) => Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        _title(enabled, status),
                        style: TextStyle(fontSize: 14, color: c.textMain),
                      ),
                      const SizedBox(height: 4),
                      Text(
                        L10n.t('whisper_toggle_desc'),
                        style: TextStyle(fontSize: 12, color: c.textDim),
                      ),
                    ],
                  ),
                ),
                const SizedBox(width: 12),
                Switch(
                  value: enabled || status.busy,
                  activeThumbColor: MemoTheme.accent,
                  inactiveThumbColor: c.textDim,
                  inactiveTrackColor: c.bgHover,
                  trackOutlineColor: WidgetStateProperty.all(c.borderHover),
                  onChanged: (_) =>
                      ref.read(whisperEnabledProvider.notifier).toggle(),
                ),
              ],
            ),
            if (status.state == 'downloading') ...[
              const SizedBox(height: 12),
              ClipRRect(
                borderRadius: BorderRadius.circular(999),
                child: LinearProgressIndicator(
                  value: status.percent > 0 ? status.percent / 100 : null,
                  minHeight: 4,
                  backgroundColor: c.bgElement,
                  color: MemoTheme.accent,
                ),
              ),
            ] else if (_note(enabled, status) case final note?) ...[
              const SizedBox(height: 10),
              Text(
                note,
                style: TextStyle(
                  fontSize: 12,
                  height: 1.4,
                  color: status.error.isNotEmpty ? MemoTheme.red : c.textMuted,
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }

  String _title(bool enabled, VoiceInputStatus status) =>
      switch (status.state) {
        'downloading' => L10n.t('whisper_downloading', {
          'percent': status.percent.toStringAsFixed(0),
        }),
        'starting' => L10n.t('whisper_starting'),
        _ => L10n.t(enabled ? 'whisper_active' : 'whisper_disabled'),
      };

  /// What the person should know before or after pressing the switch.
  String? _note(bool enabled, VoiceInputStatus status) {
    if (status.error.isNotEmpty) return status.error;
    if (status.state == 'engine_missing') {
      return L10n.t('whisper_engine_missing');
    }
    if (!enabled && !status.busy && status.toDownload > 0) {
      return L10n.t('whisper_needs_download', {
        'size': '${(status.toDownload / 1000000).round()} MB',
      });
    }
    return null;
  }
}
