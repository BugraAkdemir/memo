import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../models/message_reading.dart';
import 'auth_gate_provider.dart';
import 'chat_provider.dart';
import 'gate_guard.dart';

/// The switches that let an AI model read what others write to the person. Null
/// while unknown: the gate is up, or this account may not see them.
final messageReadingProvider =
    AsyncNotifierProvider<MessageReadingNotifier, MessageReading?>(MessageReadingNotifier.new);

class MessageReadingNotifier extends AsyncNotifier<MessageReading?> {
  bool _saving = false;

  @override
  Future<MessageReading?> build() async {
    if (authGateBlocked(ref.read(authGateProvider).valueOrNull)) return null;
    try {
      return MessageReading.fromJson(await ref.read(apiClientProvider).getMessageReading());
    } catch (_) {
      return null; // an older backend, or an account that is not the owner's
    }
  }

  /// Changes one of whatsapp_plans, mail_ai, mail_memory, told.
  Future<void> change(String field, bool value) async {
    if (_saving) return;
    _saving = true;
    try {
      state = AsyncData(MessageReading.fromJson(
        await ref.read(apiClientProvider).updateMessageReading({field: value}),
      ));
    } catch (e) {
      ref.read(errorMessageProvider.notifier).state =
          L10n.t('message_reading_failed', {'e': FriendlyError.describeGeneric(e)});
    } finally {
      _saving = false;
    }
  }
}
