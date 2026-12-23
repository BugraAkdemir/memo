import 'package:flutter/material.dart';

import '../core/l10n.dart';
import '../core/theme.dart';

/// Whether there is a mouse to hover with. On a touch device the actions of a
/// message are always visible, and larger.
bool isTouchDevice(BuildContext context) => switch (Theme.of(context).platform) {
      TargetPlatform.android ||
      TargetPlatform.iOS ||
      TargetPlatform.fuchsia =>
        true,
      _ => false,
    };

/// One quiet icon in the row under a message. Reachable with a tap, with the
/// mouse and with Tab.
class MessageActionButton extends StatelessWidget {
  const MessageActionButton({
    super.key,
    required this.icon,
    required this.tooltip,
    required this.color,
    required this.onTap,
    this.label = '',
  });

  final Widget icon;
  final String tooltip;
  final Color color;

  /// A short text next to the icon, such as a number.
  final String label;

  /// Called with the place on the screen where a menu could open. Null: the icon
  /// only tells something.
  final void Function(Offset position)? onTap;

  @override
  Widget build(BuildContext context) {
    final touch = isTouchDevice(context);
    final size = touch ? 36.0 : 28.0;
    final tapped = onTap;
    return Tooltip(
      message: tooltip,
      child: Semantics(
        button: tapped != null,
        label: tooltip,
        child: Material(
          type: MaterialType.transparency,
          child: InkWell(
            borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
            onTap: tapped == null
                ? null
                : () {
                    final box = context.findRenderObject();
                    tapped(box is RenderBox
                        ? box.localToGlobal(Offset(0, box.size.height))
                        : Offset.zero);
                  },
            child: ConstrainedBox(
              constraints: BoxConstraints(minWidth: size, minHeight: size),
              child: Padding(
                padding: EdgeInsets.symmetric(horizontal: label.isEmpty ? 0 : 6),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  mainAxisAlignment: MainAxisAlignment.center,
                  children: [
                    IconTheme.merge(
                      data: IconThemeData(size: touch ? 18 : 15, color: color),
                      child: icon,
                    ),
                    if (label.isNotEmpty) ...[
                      const SizedBox(width: 4),
                      Text(label, style: TextStyle(fontSize: 11, color: color)),
                    ],
                  ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}

/// What came out of [EditMessageDialog]: the text, and whether the question is to
/// be asked again with it.
typedef EditedMessage = ({String text, bool send});

/// Edits the text of a message. For a question that can be asked again the main
/// button does that: people who correct a question want another answer.
class EditMessageDialog extends StatefulWidget {
  const EditMessageDialog({
    super.key,
    required this.text,
    this.canSend = false,
    this.removes = 0,
  });

  final String text;
  final bool canSend;

  /// How many messages come after this one.
  final int removes;

  @override
  State<EditMessageDialog> createState() => _EditMessageDialogState();
}

class _EditMessageDialogState extends State<EditMessageDialog> {
  late final _controller = TextEditingController(text: widget.text);

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  void _close({required bool send}) {
    final EditedMessage result = (text: _controller.text.trim(), send: send);
    Navigator.of(context).pop(result);
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: Text(L10n.t('edit_message')),
      content: SizedBox(
        width: 480,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Flexible(
              child: TextField(
                controller: _controller,
                decoration: InputDecoration(
                  hintText: L10n.t('edit_message_hint'),
                  border: const OutlineInputBorder(),
                ),
                minLines: 3,
                maxLines: 10,
                autofocus: true,
              ),
            ),
            if (widget.canSend && widget.removes > 0) ...[
              const SizedBox(height: 10),
              Text(
                L10n.t('edit_message_removes', {'n': '${widget.removes}'}),
                style: TextStyle(fontSize: 12, color: MemoTheme.of(context).textMuted),
              ),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.of(context).pop(),
          child: Text(L10n.t('cancel')),
        ),
        if (widget.canSend) ...[
          TextButton(
            onPressed: () => _close(send: false),
            child: Text(L10n.t('edit_message_only_save')),
          ),
          FilledButton(
            onPressed: () => _close(send: true),
            child: Text(L10n.t('edit_message_send')),
          ),
        ] else
          FilledButton(
            onPressed: () => _close(send: false),
            child: Text(L10n.t('save')),
          ),
      ],
    );
  }
}
