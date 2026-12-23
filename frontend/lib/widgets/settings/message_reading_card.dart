import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/message_reading.dart';
import '../../providers/message_reading_provider.dart';

/// The consent for one channel: may an AI model read what others write to the
/// person? Off until they say so. Says which model that would be.
class MessageReadingCard extends ConsumerWidget {
  const MessageReadingCard.whatsapp({super.key}) : mail = false;
  const MessageReadingCard.mail({super.key}) : mail = true;

  final bool mail;

  Widget _row(BuildContext context, String title, bool value, ValueChanged<bool>? onChanged) {
    final c = MemoTheme.of(context);
    return Row(
      children: [
        Expanded(
          child: Text(
            title,
            style: TextStyle(fontSize: 14, fontWeight: FontWeight.w600, color: c.textMain),
          ),
        ),
        const SizedBox(width: 10),
        Semantics(
          label: title,
          child: Switch(
            value: value,
            onChanged: onChanged,
            activeThumbColor: MemoTheme.accent,
            inactiveThumbColor: c.textDim,
            inactiveTrackColor: c.bgHover,
            trackOutlineColor: WidgetStateProperty.all(c.borderHover),
          ),
        ),
      ],
    );
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final MessageReading? r = ref.watch(messageReadingProvider).valueOrNull;
    if (r == null) return const SizedBox.shrink();
    final c = MemoTheme.of(context);
    final notifier = ref.read(messageReadingProvider.notifier);
    final on = mail ? r.mailAi : r.whatsappPlans;
    final reader = mail ? r.mailReader : r.whatsappReader;
    final dim = TextStyle(fontSize: 12, height: 1.45, color: c.textDim);
    return Container(
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: c.borderSoft),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          _row(
            context,
            L10n.t(mail ? 'message_reading_mail_title' : 'message_reading_whatsapp_title'),
            on,
            (v) => notifier.change(mail ? 'mail_ai' : 'whatsapp_plans', v),
          ),
          const SizedBox(height: 6),
          Text(L10n.t(mail ? 'message_reading_mail_desc' : 'message_reading_whatsapp_desc'), style: dim),
          const SizedBox(height: 6),
          Text(
            reader.isEmpty
                ? L10n.t('message_reading_local')
                : L10n.t('message_reading_model', {'model': reader}),
            style: dim.copyWith(color: reader.isEmpty ? c.textDim : MemoTheme.warningOrange),
          ),
          if (mail) ...[
            const SizedBox(height: 14),
            _row(
              context,
              L10n.t('message_reading_mail_memory_title'),
              r.mailMemory,
              (v) => notifier.change('mail_memory', v),
            ),
            const SizedBox(height: 6),
            Text(L10n.t('message_reading_mail_memory_desc'), style: dim),
          ],
        ],
      ),
    );
  }
}
