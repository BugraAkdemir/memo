import 'dart:typed_data';

import 'package:file_picker/file_picker.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';

/// The backend refuses more than this (`maxMailAttachment`).
const maxMailAttachmentBytes = 50 * 1024 * 1024;

/// File types Memo offers to open after saving them. They are only looked at;
/// a program, a script or a document with macros is saved and never started.
const _openable = {
  'pdf', 'txt', 'csv', 'png', 'jpg', 'jpeg', 'gif', 'webp', 'docx', 'xlsx', 'pptx', 'odt', 'ods', 'odp',
};

bool canOpenAttachment(String fileName) {
  final dot = fileName.lastIndexOf('.');
  return dot > 0 && _openable.contains(fileName.substring(dot + 1).toLowerCase());
}

/// Turns the sender's name for a file into a plain file name: no folders, no
/// characters that cannot be seen, no leading dots.
String safeAttachmentName(String name) {
  final plain = name
      .split(RegExp(r'[/\\]'))
      .last
      .replaceAll(RegExp(r'[\p{Cc}\p{Cf}<>:"|?*]', unicode: true), '')
      .trim()
      .replaceFirst(RegExp(r'^\.+'), '');
  if (plain.isEmpty) return L10n.t('mail_attachment_unnamed');
  final runes = plain.runes.toList();
  if (runes.length <= 150) return plain;
  // The extension stays.
  return '${String.fromCharCodes(runes.take(70))}…${String.fromCharCodes(runes.skip(runes.length - 70))}';
}

/// Writes an attachment where the person chooses; null when they cancelled.
typedef AttachmentSaver = Future<Uri?> Function(String fileName, Uint8List bytes);

/// A provider so that tests need no native dialog.
final attachmentSaverProvider = Provider<AttachmentSaver>(
  (ref) => (fileName, bytes) => FilePicker.saveFile(
        dialogTitle: L10n.t('mail_attachment_save'),
        fileName: fileName,
        bytes: bytes,
        type: FileType.any,
      ),
);
