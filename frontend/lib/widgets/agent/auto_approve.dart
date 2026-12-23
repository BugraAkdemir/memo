import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../providers/agent_provider.dart';

/// Switches auto-approve: the agent runs every tool without asking first, in
/// every chat of this Memo. Every switch in the app comes through here. Turning
/// it on asks and says what it means; turning it off is instant.
Future<void> switchAutoApprove(BuildContext context, WidgetRef ref, {required bool on}) async {
  if (on) {
    final sure = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        icon: Icon(Icons.lock_open_rounded, color: MemoTheme.warningOrange),
        title: Text(L10n.t('auto_approve_ask_title')),
        content: Text(L10n.t('auto_approve_ask_body')),
        scrollable: true,
        actions: [
          TextButton(
            autofocus: true,
            onPressed: () => Navigator.of(ctx).pop(false),
            child: Text(L10n.t('auto_approve_keep_asking')),
          ),
          TextButton(
            key: const Key('auto_approve_confirm'),
            onPressed: () => Navigator.of(ctx).pop(true),
            style: TextButton.styleFrom(foregroundColor: MemoTheme.warningOrange),
            child: Text(L10n.t('auto_approve_turn_on')),
          ),
        ],
      ),
    );
    if (sure != true || !context.mounted) return;
  }
  await ref.read(agentAutoPermissionProvider.notifier).setEnabled(on);
}
