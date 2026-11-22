import 'package:flutter/material.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/mail.dart';
import 'mail_format.dart';

final _whitespace = RegExp(r'\s+');

/// Inbox column: dense, scannable rows (avatar, sender, time, subject,
/// snippet, Memo's classification tags) with loading / error / empty states.
class MailListPane extends StatelessWidget {
  const MailListPane({
    super.key,
    required this.messages,
    required this.selectedSeqNum,
    required this.loading,
    required this.error,
    required this.onSelect,
    required this.onRetry,
  });

  final List<MailMessageSummary> messages;
  final int? selectedSeqNum;
  final bool loading;
  final String? error;
  final ValueChanged<int> onSelect;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final Widget child;
    if (loading && messages.isEmpty) {
      child = const Center(child: CircularProgressIndicator(strokeWidth: 2));
    } else if (error != null) {
      child = _CenteredState(
        icon: Icons.cloud_off_outlined,
        text: L10n.t('mail_error_prefix', {'err': error!}),
        color: MemoTheme.red,
        action: OutlinedButton.icon(
          onPressed: onRetry,
          icon: const Icon(Icons.refresh, size: 16),
          label: Text(L10n.t('retry')),
        ),
      );
    } else if (messages.isEmpty) {
      child = _CenteredState(
        icon: Icons.inbox_outlined,
        text: L10n.t('mail_inbox_empty'),
        color: c.textDim,
      );
    } else {
      child = ListView.builder(
        padding: const EdgeInsets.symmetric(vertical: 6),
        itemCount: messages.length,
        itemExtent: 92,
        itemBuilder: (context, i) {
          final msg = messages[i];
          return _MailListRow(
            message: msg,
            selected: msg.seqNum == selectedSeqNum,
            onTap: () => onSelect(msg.seqNum),
          );
        },
      );
    }
    return Container(
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        children: [
          if (loading && messages.isNotEmpty)
            const LinearProgressIndicator(minHeight: 2),
          Expanded(child: child),
        ],
      ),
    );
  }
}

class _MailListRow extends StatelessWidget {
  const _MailListRow({
    required this.message,
    required this.selected,
    required this.onTap,
  });

  final MailMessageSummary message;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final sender = parseMailAddress(message.from);
    final unread = !message.seen;
    final subject = message.subject.trim().isEmpty
        ? L10n.t('mail_no_subject')
        : message.subject.trim();
    final tags = <Widget>[
      if (message.hasCalendarInvite)
        _Tag(label: L10n.t('mail_badge_calendar'), color: MemoTheme.green),
      if (message.hasListUnsub)
        _Tag(label: L10n.t('mail_badge_bulk'), color: c.textDim),
      if (message.isAutoSubmitted)
        _Tag(label: L10n.t('mail_badge_auto'), color: c.textDim),
    ];
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
      child: Material(
        color: selected ? c.bgElement : Colors.transparent,
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        child: InkWell(
          onTap: onTap,
          borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
          hoverColor: c.bgHover,
          child: Row(
            children: [
              AnimatedContainer(
                duration: const Duration(milliseconds: 160),
                width: 3,
                margin: const EdgeInsets.symmetric(vertical: 10),
                decoration: BoxDecoration(
                  color: selected ? MemoTheme.accent : Colors.transparent,
                  borderRadius: BorderRadius.circular(2),
                ),
              ),
              const SizedBox(width: 9),
              Padding(
                padding: const EdgeInsets.only(top: 12),
                child: Align(
                  alignment: Alignment.topCenter,
                  child: MailAvatar(address: sender, size: 34),
                ),
              ),
              const SizedBox(width: 12),
              Expanded(
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(0, 10, 12, 10),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      Row(
                        children: [
                          Expanded(
                            child: Text(
                              sender.label,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 13,
                                fontWeight: unread
                                    ? FontWeight.w700
                                    : FontWeight.w500,
                                color: unread ? c.textMain : c.textSecondary,
                              ),
                            ),
                          ),
                          const SizedBox(width: 8),
                          Text(
                            formatMailListDate(message.date),
                            style: TextStyle(
                              fontSize: 11,
                              fontWeight: unread
                                  ? FontWeight.w600
                                  : FontWeight.w400,
                              color: unread ? MemoTheme.accent : c.textDim,
                            ),
                          ),
                        ],
                      ),
                      const SizedBox(height: 3),
                      Row(
                        children: [
                          if (unread)
                            Container(
                              width: 6,
                              height: 6,
                              margin: const EdgeInsets.only(right: 6),
                              decoration: const BoxDecoration(
                                color: MemoTheme.accent,
                                shape: BoxShape.circle,
                              ),
                            ),
                          Expanded(
                            child: Text(
                              subject,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 12.5,
                                fontWeight: unread
                                    ? FontWeight.w600
                                    : FontWeight.w400,
                                color: c.textMain,
                              ),
                            ),
                          ),
                        ],
                      ),
                      const SizedBox(height: 4),
                      Row(
                        children: [
                          Expanded(
                            child: Text(
                              message.snippet.replaceAll(_whitespace, ' '),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 11.5,
                                color: c.textDim,
                              ),
                            ),
                          ),
                          for (final tag in tags) ...[
                            const SizedBox(width: 6),
                            tag,
                          ],
                        ],
                      ),
                    ],
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _Tag extends StatelessWidget {
  const _Tag({required this.label, required this.color});

  final String label;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
      decoration: BoxDecoration(
        borderRadius: BorderRadius.circular(4),
        border: Border.all(color: color.withValues(alpha: 0.45)),
      ),
      child: Text(
        label,
        style: TextStyle(
          fontSize: 10,
          fontWeight: FontWeight.w600,
          color: color,
        ),
      ),
    );
  }
}

class _CenteredState extends StatelessWidget {
  const _CenteredState({
    required this.icon,
    required this.text,
    required this.color,
    this.action,
  });

  final IconData icon;
  final String text;
  final Color color;
  final Widget? action;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(icon, size: 32, color: c.textDim),
            const SizedBox(height: 10),
            Text(
              text,
              textAlign: TextAlign.center,
              style: TextStyle(fontSize: 12.5, color: color),
            ),
            if (action != null) ...[const SizedBox(height: 12), action!],
          ],
        ),
      ),
    );
  }
}
