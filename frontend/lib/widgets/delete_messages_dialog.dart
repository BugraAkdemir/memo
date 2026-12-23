import 'package:flutter/material.dart';

import '../core/l10n.dart';
import '../core/theme.dart';

/// Asks before a channel is disconnected, and whether the messages Memo stored
/// from it go as well. Null: cancelled. Otherwise whether to delete them.
Future<bool?> confirmDisconnect(
  BuildContext context, {
  required String title,
  required String body,
  required String checkbox,
  required String action,
}) {
  var delete = false;
  return showDialog<bool>(
    context: context,
    builder: (ctx) => StatefulBuilder(
      builder: (ctx, setState) => AlertDialog(
        title: Text(title),
        content: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(body),
              const SizedBox(height: 12),
              CheckboxListTile(
                contentPadding: EdgeInsets.zero,
                controlAffinity: ListTileControlAffinity.leading,
                value: delete,
                onChanged: (v) => setState(() => delete = v ?? false),
                title: Text(checkbox),
              ),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: Text(L10n.t('cancel')),
          ),
          TextButton(
            onPressed: () => Navigator.pop(ctx, delete),
            child: Text(action, style: TextStyle(color: MemoTheme.red)),
          ),
        ],
      ),
    ),
  );
}
