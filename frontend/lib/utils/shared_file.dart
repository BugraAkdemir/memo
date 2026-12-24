import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:url_launcher/url_launcher.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../providers/chat_provider.dart' show apiClientProvider;
import 'mail_attachments.dart';

/// Saves a file that Memo hands over in a chat (internal/app/sendfile.go) where the
/// person chooses. Elsewhere the browser does this, but a browser cannot show the key
/// that Memo asks the programs of this computer for (core/local_key.dart).
Future<void> saveSharedFile(BuildContext context, String path) async {
  final providers = ProviderScope.containerOf(context, listen: false);
  final messenger = ScaffoldMessenger.of(context);
  void say(String text, {SnackBarAction? action}) => messenger.showSnackBar(
        SnackBar(content: Text(text), behavior: SnackBarBehavior.floating, action: action),
      );
  try {
    final (name, bytes) = await providers.read(apiClientProvider).downloadSharedFile(path);
    final saved = await providers.read(attachmentSaverProvider)(safeAttachmentName(name), bytes);
    if (saved == null) return; // cancelled
    final onDisk = saved.scheme == 'file';
    say(
      L10n.t('mail_attachment_saved', {'path': onDisk ? saved.toFilePath() : name}),
      action: onDisk && canOpenAttachment(saved.path)
          ? SnackBarAction(
              label: L10n.t('mail_attachment_open'),
              onPressed: () => unawaited(launchUrl(saved)),
            )
          : null,
    );
  } catch (e) {
    say(FriendlyError.describeGeneric(e));
  }
}
