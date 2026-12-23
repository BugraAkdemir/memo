import 'package:flutter/material.dart';

import '../core/l10n.dart';

/// Asks before Memo may send replies in the person's name without showing them
/// first. [name] is the one person this is about, null for everybody.
Future<bool> confirmAutomaticReplies(
  BuildContext context, {
  required int seconds,
  required bool decisionReady,
  String? name,
}) async {
  final yes = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(L10n.t('auto_confirm_title')),
      content: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              name == null
                  ? L10n.t('auto_confirm_everyone', {'n': '$seconds'})
                  : L10n.t('auto_confirm_person', {'n': '$seconds', 'name': name}),
            ),
            if (!decisionReady) ...[
              const SizedBox(height: 12),
              Text(L10n.t('auto_needs_decision')),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(ctx, false),
          child: Text(L10n.t('cancel')),
        ),
        FilledButton(
          onPressed: () => Navigator.pop(ctx, true),
          child: Text(L10n.t('auto_confirm_yes')),
        ),
      ],
    ),
  );
  return yes == true;
}
