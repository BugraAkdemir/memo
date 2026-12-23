import 'dart:math' as math;

import 'package:flutter/material.dart';

import '../core/l10n.dart';
import '../core/theme.dart';

/// Max width for a message bubble's content, given the ACTUAL width this
/// row was laid out at (from a LayoutBuilder, not MediaQuery's window width,
/// which knows nothing about the sidebar or BrowserPane next to the chat).
/// Leaves room for the avatar and its margin (~42px) and caps at 640 so a
/// bubble doesn't look absurdly wide on an ultra-wide monitor.
double _bubbleMaxWidth(double availableWidth) {
  return math.min((availableWidth - 42).clamp(80.0, double.infinity), 640.0);
}

/// Memo's mark next to its messages.
class MemoAvatar extends StatelessWidget {
  const MemoAvatar({super.key});

  @override
  Widget build(BuildContext context) {
    final round = MemoTheme.design.messages == MessageLayout.messenger;
    return Container(
      width: 32,
      height: 32,
      margin: const EdgeInsets.only(right: 10, top: 2),
      decoration: BoxDecoration(
        color: MemoTheme.accentMuted,
        borderRadius: BorderRadius.circular(round ? 16 : 10),
        border: round
            ? null
            : Border.all(color: MemoTheme.accent.withValues(alpha: 0.3)),
      ),
      child: Center(
        child: Text(
          L10n.t('memo_monogram'),
          style: TextStyle(
            fontSize: 14,
            fontWeight: FontWeight.bold,
            color: MemoTheme.accent,
          ),
        ),
      ),
    );
  }
}

/// Places one message the way the active design lays out a conversation:
/// bubbles, plain text in a reading column, messenger balloons, full-width
/// rows or console lines (see [MessageLayout]). The content is the same.
class MessageFrame extends StatelessWidget {
  const MessageFrame({
    super.key,
    required this.isUser,
    required this.child,
    this.time = '',
    this.wrap,
  });

  final bool isUser;
  final Widget child;

  /// Shown in the name line of the row layout.
  final String time;

  /// Adds hover and context-menu handling around the visible message, not
  /// around the empty space beside it.
  final Widget Function(Widget message)? wrap;

  /// Text colour inside the person's own message when it differs from the
  /// normal one: messenger balloons are filled with the accent colour, and
  /// the console prints what was typed in it.
  static Color? userInk(BuildContext context) =>
      switch (MemoTheme.design.messages) {
        MessageLayout.messenger => MemoTheme.of(context).textInverse,
        MessageLayout.console => MemoTheme.accent,
        _ => null,
      };

  /// Padding of the message list. Rows run from edge to edge.
  static EdgeInsets get listPadding =>
      MemoTheme.design.messages == MessageLayout.rows
          ? EdgeInsets.zero
          : const EdgeInsets.symmetric(horizontal: 24, vertical: 16);

  Widget _wrapped(Widget message) => wrap?.call(message) ?? message;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return switch (MemoTheme.design.messages) {
      MessageLayout.bubbles => _bubble(
          BoxDecoration(
            color: isUser ? MemoTheme.accentMuted : c.bgPanel,
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
            border: Border.all(
              color: isUser
                  ? MemoTheme.accent.withValues(alpha: 0.2)
                  : c.borderSoft,
            ),
          ),
        ),
      MessageLayout.messenger => _bubble(
          BoxDecoration(
            color: isUser ? MemoTheme.accent : c.bgPanel,
            // One small corner points at whoever is speaking.
            borderRadius: BorderRadius.circular(MemoTheme.radiusMd).copyWith(
              bottomRight: isUser ? const Radius.circular(6) : null,
              bottomLeft: isUser ? null : const Radius.circular(6),
            ),
            boxShadow: isUser ? null : MemoTheme.shadowSm,
          ),
        ),
      MessageLayout.page => _page(c),
      MessageLayout.rows => _row(c),
      MessageLayout.console => _console(c),
    };
  }

  Widget _bubble(BoxDecoration decoration) {
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: LayoutBuilder(
        builder: (context, constraints) => Row(
          mainAxisAlignment:
              isUser ? MainAxisAlignment.end : MainAxisAlignment.start,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (!isUser) const MemoAvatar(),
            _wrapped(
              ConstrainedBox(
                constraints: BoxConstraints(
                  maxWidth: _bubbleMaxWidth(constraints.maxWidth),
                ),
                child: Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
                  decoration: decoration,
                  child: child,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _page(ThemeColors c) {
    return Center(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxWidth: MemoTheme.design.columnMaxWidth ?? double.infinity,
        ),
        child: Padding(
          padding: const EdgeInsets.only(bottom: 22),
          child: isUser
              ? LayoutBuilder(
                  builder: (context, constraints) => Align(
                    alignment: Alignment.centerRight,
                    child: _wrapped(
                      ConstrainedBox(
                        constraints: BoxConstraints(
                          maxWidth: constraints.maxWidth * 0.82,
                        ),
                        child: Container(
                          padding: const EdgeInsets.symmetric(
                            horizontal: 16,
                            vertical: 10,
                          ),
                          decoration: BoxDecoration(
                            color: c.bgElement,
                            borderRadius:
                                BorderRadius.circular(MemoTheme.radiusMd),
                          ),
                          child: child,
                        ),
                      ),
                    ),
                  ),
                )
              : _wrapped(SizedBox(width: double.infinity, child: child)),
        ),
      ),
    );
  }

  Widget _row(ThemeColors c) {
    return _wrapped(
      Container(
        width: double.infinity,
        padding: const EdgeInsets.fromLTRB(24, 10, 24, 12),
        decoration: BoxDecoration(
          color: isUser ? null : c.bgPanel.withValues(alpha: 0.6),
          border: Border(bottom: BorderSide(color: c.borderSoft)),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Text(
                  L10n.t(isUser ? 'message_author_you' : 'message_author_memo'),
                  style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w600,
                    color: isUser ? c.textMain : MemoTheme.accent,
                  ),
                ),
                if (time.isNotEmpty) ...[
                  const SizedBox(width: 10),
                  Text(time, style: TextStyle(fontSize: 11, color: c.textDim)),
                ],
              ],
            ),
            const SizedBox(height: 3),
            child,
          ],
        ),
      ),
    );
  }

  Widget _console(ThemeColors c) {
    return Padding(
      padding: const EdgeInsets.only(bottom: 14),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          ExcludeSemantics(
            child: Text(
              isUser ? '❯' : '◆',
              style: TextStyle(
                fontSize: MemoTheme.design.messageFontSize,
                height: MemoTheme.design.messageLineHeight,
                color: MemoTheme.accent,
              ),
            ),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: _wrapped(SizedBox(width: double.infinity, child: child)),
          ),
        ],
      ),
    );
  }
}
