import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/friendly_error.dart';
import '../../../core/l10n.dart';
import '../../../core/system_install.dart';
import '../../../core/theme.dart';
import '../../../providers/telemetry_provider.dart';
import '../only_this_computer_switch.dart';

class PrivacyTab extends ConsumerStatefulWidget {
  const PrivacyTab({super.key});

  @override
  ConsumerState<PrivacyTab> createState() => _PrivacyTabState();
}

class _PrivacyTabState extends ConsumerState<PrivacyTab> {
  bool _busy = false;
  String? _error;

  Future<void> _setSharing(bool share) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await ref.read(telemetryActionsProvider).answer(share);
      await ref.read(telemetryStatusProvider.future);
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = L10n.t('telemetry_failed', {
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
    return ListView(
      padding: const EdgeInsets.all(32),
      children: [
        Text(
          L10n.t('tab_privacy'),
          style: Theme.of(context).textTheme.headlineSmall?.copyWith(
            fontWeight: FontWeight.bold,
            color: theme.textMain,
          ),
        ),
        const SizedBox(height: 24),
        const OnlyThisComputerSwitch(),
        // A Memo that the operating system brought has no summary to share.
        if (!partOfSystem) ..._sharing(theme),
      ],
    );
  }

  List<Widget> _sharing(ThemeColors theme) {
    final answer = ref.watch(telemetryStatusProvider);
    final status = answer.valueOrNull;
    // Not knowing is not "off": sharing may well be on.
    final loading = status == null && answer.isLoading;
    return [
      Row(
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  L10n.t('privacy_share_usage_title'),
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    color: theme.textMain,
                  ),
                ),
                const SizedBox(height: 6),
                Text(
                  L10n.t('privacy_share_usage_desc'),
                  style: TextStyle(height: 1.5, color: theme.textMuted),
                ),
              ],
            ),
          ),
          const SizedBox(width: 16),
          if (loading)
            const SizedBox(
              width: 22,
              height: 22,
              child: CircularProgressIndicator(strokeWidth: 2.5),
            )
          else if (status != null)
            Semantics(
              label: L10n.t('privacy_share_usage_title'),
              child: Switch.adaptive(
                key: const Key('telemetrySharingToggle'),
                value: status.sharing,
                onChanged: _busy || status.envOff ? null : _setSharing,
              ),
            ),
        ],
      ),
      if (status == null && !loading) ...[
        const SizedBox(height: 12),
        Text(
          L10n.t('privacy_status_unknown'),
          style: TextStyle(color: MemoTheme.red),
        ),
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton(
            onPressed: () => ref.invalidate(telemetryStatusProvider),
            child: Text(L10n.t('retry')),
          ),
        ),
      ],
      if (status != null && status.envOff) ...[
        const SizedBox(height: 12),
        Text(
          L10n.t('telemetry_env_off'),
          style: TextStyle(height: 1.5, color: theme.textMuted),
        ),
      ],
      if (_error != null) ...[
        const SizedBox(height: 12),
        Text(_error!, style: TextStyle(color: MemoTheme.red)),
      ],
    ];
  }
}
