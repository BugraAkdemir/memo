import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/friendly_error.dart';
import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/only_this_computer_provider.dart';
import '../words_destination_badge.dart';

/// Settings › Privacy: the switch that keeps every word on this computer. It is
/// enforced by the backend (internal/localonly); this is only its handle.
class OnlyThisComputerSwitch extends ConsumerStatefulWidget {
  const OnlyThisComputerSwitch({super.key});

  @override
  ConsumerState<OnlyThisComputerSwitch> createState() =>
      _OnlyThisComputerSwitchState();
}

class _OnlyThisComputerSwitchState
    extends ConsumerState<OnlyThisComputerSwitch> {
  bool _busy = false;
  String? _error;

  Future<void> _set(bool on) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await ref.read(onlyThisComputerProvider.notifier).setEnabled(on);
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = L10n.t('only_here_save_failed', {
            'error': FriendlyError.describeGeneric(e),
          });
        });
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    final answer = ref.watch(onlyThisComputerProvider);
    final value = answer.valueOrNull;
    // A backend from before the switch has nothing to show.
    if (value == null && !answer.hasError) return const SizedBox.shrink();
    final blocked = value != null && watchWordsDestination(ref).blocked;
    return Padding(
      padding: const EdgeInsets.only(bottom: 28),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      L10n.t('only_here_title'),
                      style: TextStyle(
                        fontWeight: FontWeight.w600,
                        color: theme.textMain,
                      ),
                    ),
                    const SizedBox(height: 6),
                    Text(
                      L10n.t('only_here_desc'),
                      style: TextStyle(height: 1.5, color: theme.textMuted),
                    ),
                  ],
                ),
              ),
              if (value != null) ...[
                const SizedBox(width: 16),
                Semantics(
                  label: L10n.t('only_here_title'),
                  child: Switch.adaptive(
                    key: const Key('onlyThisComputerToggle'),
                    value: value.enabled,
                    onChanged: _busy ? null : _set,
                  ),
                ),
              ],
            ],
          ),
          // Not knowing is not "off".
          if (value == null) ...[
            const SizedBox(height: 12),
            Text(
              L10n.t('only_here_unknown'),
              style: TextStyle(color: MemoTheme.red),
            ),
            TextButton(
              onPressed: () => ref.invalidate(onlyThisComputerProvider),
              child: Text(L10n.t('retry')),
            ),
          ],
          if (blocked) ...[
            const SizedBox(height: 12),
            Text(
              L10n.t('only_here_needs_local'),
              style: TextStyle(height: 1.5, color: MemoTheme.warningOrange),
            ),
          ],
          if (_error != null) ...[
            const SizedBox(height: 12),
            Text(_error!, style: TextStyle(color: MemoTheme.red)),
          ],
        ],
      ),
    );
  }
}
