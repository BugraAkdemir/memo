import 'package:flutter/material.dart';

import '../../core/l10n.dart';
import '../../core/theme.dart';
import '../../models/mail.dart';
import '../mail_body.dart';
import 'mail_format.dart';

/// Reading pane: subject, sender block, extracted facts (calendar, flight,
/// invoice, OTP), attachments and the rendered body, scrolling as one page.
class MailReaderPane extends StatelessWidget {
  const MailReaderPane({
    super.key,
    required this.detail,
    required this.loading,
    required this.error,
    required this.onReply,
    this.onAttachment,
    this.onBack,
  });

  /// Downloads and saves an attachment.
  final Future<void> Function(MailAttachmentInfo attachment)? onAttachment;
  final MailMessageDetail? detail;
  final bool loading;
  final String? error;
  final VoidCallback onReply;

  /// Narrow layouts show a back button that returns to the list.
  final VoidCallback? onBack;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final Widget child;
    if (loading) {
      child = const Center(child: CircularProgressIndicator(strokeWidth: 2));
    } else if (error != null) {
      child = _ReaderState(
        icon: Icons.error_outline,
        text: L10n.t('mail_error_prefix', {'err': error!}),
        color: MemoTheme.red,
      );
    } else if (detail == null) {
      child = _ReaderState(
        icon: Icons.mark_email_unread_outlined,
        text: L10n.t('mail_select_message_prompt'),
        color: c.textDim,
      );
    } else {
      child = _ReaderContent(
        detail: detail!,
        onReply: onReply,
        onAttachment: onAttachment,
        onBack: onBack,
      );
    }
    return Container(
      decoration: BoxDecoration(
        color: c.bgPanel,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: c.borderSoft),
      ),
      clipBehavior: Clip.antiAlias,
      child: child,
    );
  }
}

class _ReaderContent extends StatelessWidget {
  const _ReaderContent({
    required this.detail,
    required this.onReply,
    required this.onAttachment,
    required this.onBack,
  });

  final Future<void> Function(MailAttachmentInfo attachment)? onAttachment;

  final MailMessageDetail detail;
  final VoidCallback onReply;
  final VoidCallback? onBack;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final sender = parseMailAddress(detail.from);
    final subject = detail.subject.trim().isEmpty
        ? L10n.t('mail_no_subject')
        : detail.subject.trim();
    final recipients = [
      if (detail.to.isNotEmpty) '${L10n.t('mail_to')}: ${detail.to}',
      if (detail.cc.isNotEmpty) '${L10n.t('mail_cc')}: ${detail.cc}',
    ];
    final narrow = MediaQuery.sizeOf(context).width < 650;
    return SingleChildScrollView(
      padding: EdgeInsets.fromLTRB(narrow ? 14 : 28, 16, narrow ? 14 : 28, 28),
      child: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 880),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  if (onBack != null) ...[
                    IconButton(
                      tooltip: L10n.t('mail_back_to_inbox'),
                      onPressed: onBack,
                      icon: const Icon(Icons.arrow_back),
                    ),
                    const SizedBox(width: 4),
                  ],
                  Expanded(
                    child: Padding(
                      padding: const EdgeInsets.only(top: 6),
                      child: SelectableText(
                        subject,
                        style: TextStyle(
                          fontSize: 20,
                          height: 1.3,
                          fontWeight: FontWeight.w700,
                          color: c.textMain,
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(width: 12),
                  FilledButton.tonalIcon(
                    onPressed: onReply,
                    icon: const Icon(Icons.reply, size: 18),
                    label: Text(L10n.t('mail_reply')),
                  ),
                ],
              ),
              const SizedBox(height: 16),
              Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  MailAvatar(address: sender, size: 40),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Wrap(
                          spacing: 8,
                          crossAxisAlignment: WrapCrossAlignment.end,
                          children: [
                            Text(
                              sender.label,
                              style: TextStyle(
                                fontSize: 14,
                                fontWeight: FontWeight.w600,
                                color: c.textMain,
                              ),
                            ),
                            if (sender.name.isNotEmpty)
                              SelectableText(
                                sender.email,
                                style: TextStyle(
                                  fontSize: 12,
                                  color: c.textDim,
                                ),
                              ),
                          ],
                        ),
                        if (recipients.isNotEmpty) ...[
                          const SizedBox(height: 3),
                          SelectableText(
                            recipients.join('   ·   '),
                            maxLines: 2,
                            style: TextStyle(fontSize: 12, color: c.textDim),
                          ),
                        ],
                      ],
                    ),
                  ),
                  if (detail.date.isNotEmpty) ...[
                    const SizedBox(width: 12),
                    Tooltip(
                      message: detail.date,
                      child: Text(
                        formatMailFullDate(detail.date),
                        style: TextStyle(fontSize: 12, color: c.textDim),
                      ),
                    ),
                  ],
                ],
              ),
              if (_hasFacts(detail.structured)) ...[
                const SizedBox(height: 16),
                _FactStrip(structured: detail.structured),
              ],
              if (detail.attachments.isNotEmpty) ...[
                const SizedBox(height: 14),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    for (final att in detail.attachments)
                      _AttachmentChip(
                        key: ValueKey('${detail.uid}:${att.partId}'),
                        attachment: att,
                        onOpen: onAttachment,
                      ),
                  ],
                ),
              ],
              const SizedBox(height: 18),
              MailBody(
                key: ValueKey('${detail.messageId}:${detail.uid}'),
                textBody: detail.textBody,
                htmlBody: detail.htmlBody,
              ),
            ],
          ),
        ),
      ),
    );
  }

  bool _hasFacts(MailStructuredExtraction s) =>
      s.calendarInvites.isNotEmpty ||
      s.flights.isNotEmpty ||
      s.invoices.isNotEmpty ||
      s.otpCode.isNotEmpty;
}

/// Facts Memo extracted from the mail, shown as one quiet row of chips.
class _FactStrip extends StatelessWidget {
  const _FactStrip({required this.structured});

  final MailStructuredExtraction structured;

  @override
  Widget build(BuildContext context) {
    return Wrap(
      spacing: 8,
      runSpacing: 8,
      children: [
        for (final inv in structured.calendarInvites)
          _Fact(
            icon: Icons.event_available,
            title: L10n.t('mail_structured_calendar'),
            value: '${inv.summary} (${inv.startTime})',
            color: MemoTheme.green,
          ),
        for (final fl in structured.flights)
          _Fact(
            icon: Icons.flight_takeoff,
            title: L10n.t('mail_structured_flight'),
            value:
                '${fl.flightNumber} ${fl.departureAirport} → ${fl.arrivalAirport}',
            color: MemoTheme.accent,
          ),
        for (final bill in structured.invoices)
          _Fact(
            icon: Icons.receipt_long,
            title: L10n.t('mail_structured_invoice'),
            value: '${bill.providerName} ${bill.totalAmount} ${bill.currency}',
            color: MemoTheme.warningOrange,
          ),
        if (structured.otpCode.isNotEmpty)
          _Fact(
            icon: Icons.key,
            title: L10n.t('mail_structured_otp'),
            value: structured.otpCode,
            color: MemoTheme.accent,
          ),
      ],
    );
  }
}

class _Fact extends StatelessWidget {
  const _Fact({
    required this.icon,
    required this.title,
    required this.value,
    required this.color,
  });

  final IconData icon;
  final String title;
  final String value;
  final Color color;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Container(
      constraints: const BoxConstraints(maxWidth: 360),
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.10),
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: color.withValues(alpha: 0.30)),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(icon, size: 16, color: color),
          const SizedBox(width: 8),
          Flexible(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  title,
                  style: TextStyle(
                    fontSize: 10,
                    fontWeight: FontWeight.w700,
                    color: color,
                  ),
                ),
                SelectableText(
                  value,
                  style: TextStyle(fontSize: 12.5, color: c.textMain),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class _AttachmentChip extends StatefulWidget {
  const _AttachmentChip({super.key, required this.attachment, required this.onOpen});

  final MailAttachmentInfo attachment;
  final Future<void> Function(MailAttachmentInfo attachment)? onOpen;

  @override
  State<_AttachmentChip> createState() => _AttachmentChipState();
}

class _AttachmentChipState extends State<_AttachmentChip> {
  bool _loading = false;

  MailAttachmentInfo get attachment => widget.attachment;

  Future<void> _open() async {
    if (_loading) return;
    setState(() => _loading = true);
    try {
      await widget.onOpen!(attachment);
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  String _size(int bytes) {
    if (bytes <= 0) return '';
    if (bytes < 1024) return '$bytes B';
    if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(0)} KB';
    return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MB';
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final size = _size(attachment.size);
    final chip = Container(
      constraints: const BoxConstraints(maxWidth: 280),
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
      decoration: BoxDecoration(
        color: c.bgElement,
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: c.borderSoft),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (_loading)
            const SizedBox(
              width: 15,
              height: 15,
              child: CircularProgressIndicator(strokeWidth: 2),
            )
          else
            Icon(Icons.attach_file, size: 15, color: c.textDim),
          const SizedBox(width: 6),
          Flexible(
            child: Text(
              attachment.filename,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12, color: c.textMain),
            ),
          ),
          if (size.isNotEmpty) ...[
            const SizedBox(width: 6),
            Text(size, style: TextStyle(fontSize: 11, color: c.textDim)),
          ],
        ],
      ),
    );
    if (widget.onOpen == null) return chip;
    return Tooltip(
      message: L10n.t('mail_attachment_save'),
      child: InkWell(
        onTap: _loading ? null : _open,
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        child: chip,
      ),
    );
  }
}

class _ReaderState extends StatelessWidget {
  const _ReaderState({
    required this.icon,
    required this.text,
    required this.color,
  });

  final IconData icon;
  final String text;
  final Color color;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(icon, size: 40, color: c.textDim.withValues(alpha: 0.6)),
            const SizedBox(height: 12),
            Text(
              text,
              textAlign: TextAlign.center,
              style: TextStyle(fontSize: 13, color: color),
            ),
          ],
        ),
      ),
    );
  }
}
