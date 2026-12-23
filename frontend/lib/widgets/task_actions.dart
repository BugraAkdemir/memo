import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../providers/chat_provider.dart';

/// Says what starting a list means and asks. Starting is the consent for
/// everything the list does, so it names the folder it works in.
Future<bool> confirmTaskStart(
  BuildContext context,
  WidgetRef ref,
  String chatId,
) async {
  var project = '';
  for (final chat in ref.read(chatListProvider).valueOrNull ?? const []) {
    if (chat.id == chatId) project = chat.projectPath ?? '';
  }
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(L10n.t('taskloop_start_confirm_title')),
      content: SingleChildScrollView(
        child: Text(L10n.t('taskloop_start_confirm', {
          'project': project.isEmpty ? L10n.t('taskloop_this_project') : project,
        })),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(ctx).pop(false),
          child: Text(L10n.t('cancel')),
        ),
        FilledButton(
          onPressed: () => Navigator.of(ctx).pop(true),
          child: Text(L10n.t('start')),
        ),
      ],
    ),
  );
  return ok ?? false;
}

/// A cancelled list is over for good, unlike a paused one; asks first.
Future<bool> confirmTaskCancel(BuildContext context) async {
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(L10n.t('task_cancel_title')),
      content: SingleChildScrollView(child: Text(L10n.t('task_cancel_body'))),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(ctx).pop(false),
          child: Text(L10n.t('task_cancel_no')),
        ),
        FilledButton(
          onPressed: () => Navigator.of(ctx).pop(true),
          child: Text(L10n.t('task_cancel_yes')),
        ),
      ],
    ),
  );
  return ok ?? false;
}
