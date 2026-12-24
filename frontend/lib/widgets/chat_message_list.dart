import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart' show ScrollDirection;
import 'package:flutter_markdown_plus/flutter_markdown_plus.dart';
import 'package:flutter_svg/flutter_svg.dart';
import 'package:url_launcher/url_launcher.dart';

import '../core/clipboard_copy.dart';
import '../core/local_key.dart';
import '../core/theme.dart';
import '../models/chat.dart';
import '../models/agent.dart';
import '../models/agent_timeline.dart';
import '../models/task_list.dart';
import '../core/l10n.dart';
import '../core/mention_style.dart';
import '../utils/shared_file.dart';
import 'agent/agent_timeline.dart';
import 'agent/changes_card.dart';
import 'agent/task_activity_block.dart';
import 'chat_image.dart';
import 'code_block.dart';
import 'message_actions.dart';
import 'message_frame.dart';
import 'stream_progress.dart';
import '../models/stream_timing.dart';

// Opens a markdown link tapped in a chat message. A share_file download
// link (internal/app/sendfile.go's App.DeliverFile) comes back as a
// relative path — the backend has no reliable way to know which
// host/port a remote (LAN/ngrok/Tailscale) client used to reach it, so it
// leaves that to whoever already knows: the client itself, via apiBaseUrl.
// Anything not starting with "/" is treated as already-absolute (a normal
// external link) and launched as-is.
Future<void> _openChatLink(BuildContext context, String apiBaseUrl, String href) async {
  final ofMemo = href.startsWith('/');
  final url = ofMemo ? '$apiBaseUrl$href' : href;
  if (ofMemo && localKeyHeaders(url).isNotEmpty) {
    return saveSharedFile(context, href);
  }
  await launchUrl(Uri.parse(url), mode: LaunchMode.externalApplication);
}

/// Style sheets of the active look, by text colour. Building one for every
/// message on every streamed chunk is measurable, and they only change with
/// the look itself.
final Map<Color?, MarkdownStyleSheet> _styleCache = {};
int _styleCacheRevision = -1;

/// [ink] replaces the normal text colour (the person's own messages in some
/// designs, see [MessageFrame.userInk]).
MarkdownStyleSheet _buildMarkdownStyleSheet(BuildContext context, {Color? ink}) {
  if (_styleCacheRevision != MemoTheme.revision) {
    _styleCache.clear();
    _styleCacheRevision = MemoTheme.revision;
  }
  final display = Theme.of(context).textTheme.titleLarge ?? const TextStyle();
  return _styleCache.putIfAbsent(ink, () {
    // Not MemoTheme.of(context): while MaterialApp animates to a new theme
    // that returns in-between colours, and they would stay in the cache.
    final c = MemoTheme.colors;
    final size = MemoTheme.design.messageFontSize;
    final text = ink ?? c.textMain;
    final quiet = ink ?? c.textMuted;
    final link = ink ?? MemoTheme.accent;
    TextStyle heading(double extra) => display.copyWith(
      fontSize: size + extra,
      height: 1.35,
      fontWeight: FontWeight.w600,
      color: text,
    );
    return MarkdownStyleSheet(
      p: TextStyle(
        fontSize: size,
        height: MemoTheme.design.messageLineHeight,
        color: text,
      ),
      listBullet: TextStyle(fontSize: size, color: text),
      strong: TextStyle(fontWeight: FontWeight.w600, color: text),
      em: TextStyle(fontStyle: FontStyle.italic, color: quiet),
      code: TextStyle(
        fontSize: size - 1,
        color: link,
        backgroundColor: ink?.withValues(alpha: 0.16) ?? c.bgElement,
        fontFamily: MemoTheme.monoFont,
      ),
      // Opaque: in the frosted light theme the panel colour is translucent.
      codeblockDecoration: BoxDecoration(
        color: c.bgElement.withValues(alpha: 1),
        borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
        border: Border.all(color: c.borderSoft),
      ),
      blockquoteDecoration: BoxDecoration(
        border: Border(left: BorderSide(color: c.borderHover, width: 3)),
      ),
      blockquotePadding: const EdgeInsets.only(left: 12),
      h1: heading(6),
      h2: heading(4),
      h3: heading(2),
      tableHead: TextStyle(
        fontWeight: FontWeight.w600,
        color: quiet,
        fontSize: size - 1,
      ),
      tableBody: TextStyle(color: text, fontSize: size - 1),
      tableBorder: TableBorder.all(color: c.borderSoft),
      a: TextStyle(
        color: link,
        decoration: ink == null ? TextDecoration.none : TextDecoration.underline,
      ),
    );
  });
}

/// One markdown text of a message, with this app's styles, code blocks and
/// link handling.
class _MessageMarkdown extends StatelessWidget {
  const _MessageMarkdown({
    required this.data,
    required this.apiBaseUrl,
    this.isUser = false,
  });

  final String data;
  final String apiBaseUrl;
  final bool isUser;

  @override
  Widget build(BuildContext context) {
    final ink = isUser ? MessageFrame.userInk(context) : null;
    var style = _buildMarkdownStyleSheet(context, ink: ink);
    if (isUser && ink == null) {
      // A mentioned file ("@src/main.go") reads like a link — blue — in what
      // the person sent.
      style = style.copyWith(
        a: TextStyle(
          color: mentionColor(context),
          decoration: TextDecoration.none,
        ),
      );
    }
    return MarkdownBody(
      data: isUser ? linkifyMentions(data) : data,
      selectable: true,
      styleSheet: style,
      builders: {'pre': CodeBlockBuilder()},
      onTapLink: (text, href, title) {
        if (href != null && !(isUser && isMentionLink(href))) {
          _openChatLink(context, apiBaseUrl, href);
        }
      },
    );
  }
}

/// The document a message came with. The name used to be gone after the reply, and
/// a file sent without a message left an empty bubble.
class _FileChip extends StatelessWidget {
  const _FileChip({
    required this.name,
    required this.readPercent,
    required this.ink,
    required this.gap,
  });

  final String name;
  final int readPercent;
  final Color? ink;
  final bool gap;

  @override
  Widget build(BuildContext context) {
    final color = ink ?? MemoTheme.of(context).textMain;
    return Padding(
      padding: EdgeInsets.only(top: 2, bottom: gap ? 8 : 2),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
            decoration: BoxDecoration(
              borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
              border: Border.all(color: color.withValues(alpha: 0.35)),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(Icons.insert_drive_file_outlined, size: 16, color: color),
                const SizedBox(width: 6),
                Flexible(
                  child: Text(
                    name,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 13, color: color),
                  ),
                ),
              ],
            ),
          ),
          if (readPercent > 0) ...[
            const SizedBox(height: 4),
            Text(
              L10n.t('file_read_partly', {'n': '$readPercent'}),
              style: TextStyle(fontSize: 12, color: color.withValues(alpha: 0.85)),
            ),
          ],
        ],
      ),
    );
  }
}

/// Scrollable list of chat messages with markdown rendering.
class ChatMessageList extends StatefulWidget {
  final List<ChatMessage> messages;
  final bool isTyping;
  final String streamingContent;
  final String streamingThinking;
  final List<AgentEvent>? streamingAgentEvents;

  /// The text of the model's current step, as it is being written
  /// (streamingNarrationProvider).
  final String streamingNarration;
  final String statusText;
  final bool isCLIChat;
  final String apiBaseUrl;
  final void Function(int index, String newContent)? onEdit;
  final void Function(int index)? onDelete;

  /// "Try again" on the newest message. Null while that is not possible: the chat
  /// is busy, or a program of its own answers it.
  final void Function(int index)? onAskAgain;

  /// Asks an edited question again. Everything after it is removed.
  final void Function(int index, String newContent)? onEditAndSend;

  /// Shows the memories that went into an answer.
  final void Function(int index)? onShowMemories;

  /// "Remember this" on a message.
  final void Function(String text)? onRemember;

  /// The chat these messages belong to: another one opens at its end.
  final String chatId;

  /// Live Self-Driving task bound to this chat, or null. Rendered as the last
  /// item, styled like an assistant turn (v4.6.0 in-chat task block).
  final ChatTaskState? taskActivity;

  /// Timing of the in-flight turn (streamTimingProvider), or null. When set,
  /// the streaming bubble / typing indicator show a live progress line:
  /// what the turn is doing, how long it has run, and a warning if the
  /// backend has gone silent.
  final StreamTiming? streamTiming;
  final ModelRoute? modelRoute;

  const ChatMessageList({
    super.key,
    required this.messages,
    this.isTyping = false,
    this.streamingContent = '',
    this.streamingThinking = '',
    this.streamingAgentEvents,
    this.streamingNarration = '',
    this.statusText = '',
    this.isCLIChat = false,
    required this.apiBaseUrl,
    this.chatId = '',
    this.onEdit,
    this.onDelete,
    this.onAskAgain,
    this.onEditAndSend,
    this.onShowMemories,
    this.onRemember,
    this.taskActivity,
    this.streamTiming,
    this.modelRoute,
  });

  @override
  State<ChatMessageList> createState() => _ChatMessageListState();
}

class _ChatMessageListState extends State<ChatMessageList> {
  final ScrollController _scrollController = ScrollController();
  final ValueNotifier<bool> _showJumpToLatest = ValueNotifier(false);
  int _jumpGeneration = 0;

  /// The view goes along with new text. Ends when the person scrolls up, and
  /// begins again at the end of the chat.
  bool _follow = true;

  /// Opened and not touched yet: it stays at its end while messages and pictures
  /// are still being loaded.
  bool _opening = true;

  /// The first frame would show the beginning of the chat.
  bool _placed = false;

  /// We are scrolling, not the person.
  bool _autoScroll = false;

  double _lastPixels = 0;
  double? _viewport;

  @override
  void initState() {
    super.initState();
    _scrollController.addListener(_onScroll);
    _toEnd(animate: false);
  }

  void _onScroll() {
    if (!mounted) return;
    final position = _scrollController.position;
    final moved = position.pixels - _lastPixels;
    _lastPixels = position.pixels;
    if (!_autoScroll && moved != 0) {
      if (position.extentAfter < 1) {
        _follow = true;
      } else if (moved < 0) {
        _follow = false;
      } else if (_isNearBottom()) {
        _follow = true;
      }
    }
    _updateJumpVisibility();
  }

  void _updateJumpVisibility() {
    if (!mounted) return;
    _showJumpToLatest.value = !_autoScroll && !_isNearBottom();
  }

  /// The person takes over: with a finger, the wheel, a click or the keyboard.
  void _onUserScroll() {
    _jumpGeneration++;
    _autoScroll = false;
    _opening = false;
  }

  @override
  void didUpdateWidget(ChatMessageList oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.chatId != oldWidget.chatId) {
      _opening = true;
      _toEnd(animate: false);
      return;
    }
    // Their own new message is always shown, wherever they had scrolled to. A
    // question that is asked again takes the place of what was there.
    final last = widget.messages.lastOrNull;
    final lastBefore = oldWidget.messages.lastOrNull;
    if (!_opening &&
        (widget.messages.skip(oldWidget.messages.length).any((m) => m.isUser) ||
            (last != null &&
                last.isUser &&
                (lastBefore == null ||
                    !lastBefore.isUser ||
                    lastBefore.content != last.content)))) {
      _toEnd();
      return;
    }
    final messagesChanged = widget.messages.length != oldWidget.messages.length;
    final streamingLenChanged =
        widget.streamingContent.length != oldWidget.streamingContent.length ||
        widget.streamingNarration.length !=
            oldWidget.streamingNarration.length ||
        widget.streamingThinking.length != oldWidget.streamingThinking.length ||
        (widget.streamingAgentEvents?.length ?? 0) !=
            (oldWidget.streamingAgentEvents?.length ?? 0);
    final typingStarted = widget.isTyping && !oldWidget.isTyping;
    final taskAppeared =
        widget.taskActivity != null && oldWidget.taskActivity == null;
    final taskLogGrew =
        (widget.taskActivity?.log.length ?? 0) !=
        (oldWidget.taskActivity?.log.length ?? 0);

    if (messagesChanged ||
        streamingLenChanged ||
        typingStarted ||
        taskAppeared ||
        taskLogGrew) {
      if (_follow || _opening) _toEnd(animate: !_opening);
    }
  }

  bool _isNearBottom() {
    if (!_scrollController.hasClients) return true;
    final pos = _scrollController.position;
    return pos.maxScrollExtent - pos.pixels < 50;
  }

  /// Goes to the end of the chat, once the frame that is being built is laid out,
  /// and follows from there.
  Future<void> _toEnd({bool animate = true}) async {
    final generation = ++_jumpGeneration;
    _follow = true;
    _autoScroll = true;
    bool current() =>
        mounted && generation == _jumpGeneration && _scrollController.hasClients;
    await WidgetsBinding.instance.endOfFrame;
    // Lazy lists estimate the end from the items already laid out. Recheck
    // after each step so tall messages farther down are not left out.
    for (var step = 0;
        step < 50 && current() && _scrollController.position.extentAfter > 1;
        step++) {
      final end = _scrollController.position.maxScrollExtent;
      if (animate) {
        await _scrollController.animateTo(
          end,
          duration: const Duration(milliseconds: 300),
          curve: Curves.easeOut,
        );
      } else {
        _scrollController.jumpTo(end);
      }
      await WidgetsBinding.instance.endOfFrame;
    }
    if (!mounted) return;
    if (!_placed) setState(() => _placed = true);
    if (generation != _jumpGeneration) return;
    _autoScroll = false;
    _updateJumpVisibility();
  }

  @override
  void dispose() {
    _scrollController.removeListener(_onScroll);
    _scrollController.dispose();
    _showJumpToLatest.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final hasStreaming =
        widget.modelRoute != null ||
        widget.streamingContent.isNotEmpty ||
        widget.streamingNarration.isNotEmpty ||
        widget.streamingThinking.isNotEmpty ||
        (widget.streamingAgentEvents != null &&
            widget.streamingAgentEvents!.isNotEmpty);
    final showTyping = widget.isTyping && !hasStreaming;
    final hasTask = widget.taskActivity != null;
    final itemCount =
        widget.messages.length +
        (hasStreaming ? 1 : 0) +
        (showTyping ? 1 : 0) +
        (hasTask ? 1 : 0);

    final messageList = ListView.builder(
      controller: _scrollController,
      padding: MessageFrame.listPadding,
      itemCount: itemCount,
      itemBuilder: (context, index) {
        if (index < widget.messages.length) {
          final msg = widget.messages[index];
          return RepaintBoundary(
            child: _MessageBubble(
              key: ValueKey('msg_${msg.timestamp}_$index'),
              message: msg,
              index: index,
              apiBaseUrl: widget.apiBaseUrl,
              onEdit: widget.onEdit,
              onDelete: widget.onDelete,
              onAskAgain: widget.onAskAgain,
              onEditAndSend: widget.onEditAndSend,
              onShowMemories: widget.onShowMemories,
              onRemember: widget.onRemember,
              isLast: !hasStreaming &&
                  !showTyping &&
                  index == widget.messages.length - 1,
              later: widget.messages.length - 1 - index,
            ),
          );
        }
        var rest = index - widget.messages.length;
        // Streaming message — rendered as a virtual assistant bubble
        if (hasStreaming) {
          if (rest == 0) {
            return _StreamingBubble(
              content: widget.streamingContent,
              modelRoute: widget.modelRoute,
              thinking: widget.streamingThinking,
              agentEvents: widget.streamingAgentEvents,
              narration: widget.streamingNarration,
              keepWorkingCue: widget.isCLIChat,
              apiBaseUrl: widget.apiBaseUrl,
              timing: widget.streamTiming,
              statusText: widget.statusText,
            );
          }
          rest -= 1;
        }
        if (showTyping) {
          if (rest == 0) {
            return _TypingIndicator(
              statusText: widget.statusText,
              timing: widget.streamTiming,
            );
          }
          rest -= 1;
        }
        // Live task block — always last
        return TaskActivityBlock(
          key: ValueKey('task_${widget.taskActivity!.listId}'),
          state: widget.taskActivity!,
        );
      },
    );

    return NotificationListener<UserScrollNotification>(
      onNotification: (notification) {
        if (notification.depth == 0 &&
            notification.direction != ScrollDirection.idle) {
          // A new user scroll takes priority over an unfinished jump.
          _onUserScroll();
        }
        return false;
      },
      child: NotificationListener<ScrollMetricsNotification>(
        onNotification: (notification) {
          if (notification.depth == 0) {
            final viewport = notification.metrics.viewportDimension;
            final resized = _viewport != null && _viewport != viewport;
            _viewport = viewport;
            // The keyboard of a phone opened, or a picture arrived in a chat that
            // was just opened: the end stays in view.
            if (!_autoScroll &&
                notification.metrics.extentAfter > 1 &&
                (_opening || (resized && _follow))) {
              _toEnd(animate: false);
            } else {
              WidgetsBinding.instance.addPostFrameCallback((_) {
                _updateJumpVisibility();
              });
            }
          }
          return false;
        },
        child: Stack(
          fit: StackFit.expand,
          children: [
            Listener(
              onPointerDown: (_) => _opening = false,
              child: Opacity(opacity: _placed ? 1 : 0, child: messageList),
            ),
            Positioned(
              bottom: 12,
              left: 0,
              right: 0,
              child: ValueListenableBuilder<bool>(
                valueListenable: _showJumpToLatest,
                builder: (context, visible, _) {
                  if (!visible) return const SizedBox.shrink();
                  final colors = MemoTheme.of(context);
                  return Center(
                    child: Material(
                      color: colors.bgPanel,
                      elevation: 3,
                      shape: CircleBorder(
                        side: BorderSide(color: colors.borderSoft),
                      ),
                      child: IconButton(
                        tooltip: L10n.t('chat_jump_to_latest'),
                        onPressed: _toEnd,
                        icon: const Icon(Icons.arrow_downward_rounded),
                        color: colors.textMain,
                      ),
                    ),
                  );
                },
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _MessageBubble extends StatefulWidget {
  final ChatMessage message;
  final int index;
  final String apiBaseUrl;
  final void Function(int index, String newContent)? onEdit;
  final void Function(int index)? onDelete;
  final void Function(int index)? onAskAgain;
  final void Function(int index, String newContent)? onEditAndSend;
  final void Function(int index)? onShowMemories;
  final void Function(String text)? onRemember;

  /// The newest message of the chat, and nothing is being written after it.
  final bool isLast;

  /// How many messages come after this one.
  final int later;

  const _MessageBubble({
    super.key,
    required this.message,
    required this.index,
    required this.apiBaseUrl,
    this.onEdit,
    this.onDelete,
    this.onAskAgain,
    this.onEditAndSend,
    this.onShowMemories,
    this.onRemember,
    this.isLast = false,
    this.later = 0,
  });

  @override
  State<_MessageBubble> createState() => _MessageBubbleState();
}

class _MessageBubbleState extends State<_MessageBubble> {
  bool _hovering = false;

  /// The keyboard is on one of the actions of this message.
  bool _focused = false;
  bool _thinkingExpanded = false;
  Offset _tapPosition = Offset.zero;

  /// The newest answer can be asked for again, and a question that got none.
  bool get _canAskAgain =>
      widget.onAskAgain != null && widget.isLast && !widget.message.localOnly;

  String get _stats => [
        if (widget.message.tokens > 0)
          L10n.t('msg_stats_tokens', {'n': '${widget.message.tokens}'}),
        if (widget.message.durationSecs > 0)
          L10n.t('msg_stats_duration', {
            's': widget.message.durationSecs.toStringAsFixed(1),
          }),
        if (widget.message.tokensPerSecond > 0)
          L10n.t('msg_stats_tps', {
            'tps': widget.message.tokensPerSecond.toStringAsFixed(2),
          }),
      ].join(' · ');

  Future<void> _copy() async {
    final ok = await copyToClipboard(widget.message.content);
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(
        content: Text(L10n.t(ok ? 'copied' : 'copy_failed')),
        duration: const Duration(seconds: 1),
      ),
    );
  }

  Future<void> _showMenuAt(Offset position) async {
    final overlay = Overlay.of(context).context.findRenderObject();
    if (overlay is! RenderBox) return;
    final at = overlay.globalToLocal(position);
    final stats = widget.message.isUser ? '' : _stats;
    PopupMenuItem<String> item(String value, IconData icon, String key) => PopupMenuItem(
          value: value,
          child: Row(
            children: [
              Icon(icon, size: 16, color: MemoTheme.of(context).textMuted),
              const SizedBox(width: 10),
              Flexible(child: Text(L10n.t(key))),
            ],
          ),
        );
    final items = <PopupMenuEntry<String>>[
      if (widget.message.content.isNotEmpty) item('copy', Icons.copy, 'copy'),
      if (_canAskAgain) item('again', Icons.refresh, 'ask_again'),
      if (widget.onRemember != null &&
          widget.message.content.isNotEmpty &&
          !widget.message.localOnly)
        item('remember', Icons.bookmark_add_outlined, 'remember_this'),
      if (widget.onEdit != null) item('edit', Icons.edit_outlined, 'edit'),
      if (widget.onDelete != null) item('delete', Icons.delete_outline, 'delete'),
      if (stats.isNotEmpty)
        PopupMenuItem(
          enabled: false,
          height: 32,
          child: Text(stats, style: const TextStyle(fontSize: 11)),
        ),
    ];
    if (items.isEmpty) return;
    final picked = await showMenu<String>(
      context: context,
      position: RelativeRect.fromRect(at & const Size(1, 1), Offset.zero & overlay.size),
      items: items,
    );
    if (!mounted) return;
    switch (picked) {
      case 'copy':
        await _copy();
      case 'again':
        widget.onAskAgain?.call(widget.index);
      case 'remember':
        widget.onRemember?.call(widget.message.content);
      case 'edit':
        await _showEditDialog();
      case 'delete':
        await _showDeleteConfirm();
    }
  }

  Future<void> _showEditDialog() async {
    // The message may be gone from the screen when the dialog closes.
    final index = widget.index;
    final save = widget.onEdit;
    final send = widget.onEditAndSend;
    final dialog = EditMessageDialog(
      text: widget.message.content,
      canSend: send != null && widget.message.isUser && !widget.message.localOnly,
      removes: widget.later,
    );
    final result = await showDialog<EditedMessage>(
      context: context,
      builder: (_) => dialog,
    );
    if (result == null || result.text.isEmpty) return;
    if (result.send) {
      send?.call(index, result.text);
    } else {
      save?.call(index, result.text);
    }
  }

  Future<void> _showDeleteConfirm() async {
    final index = widget.index;
    final delete = widget.onDelete;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('delete_message')),
        content: Text(L10n.t('delete_message_confirm')),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(false),
            child: Text(L10n.t('cancel')),
          ),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(true),
            style: FilledButton.styleFrom(backgroundColor: MemoTheme.red),
            child: Text(L10n.t('delete')),
          ),
        ],
      ),
    );
    if (confirmed == true) delete?.call(index);
  }

  @override
  Widget build(BuildContext context) {
    final isUser = widget.message.isUser;
    final ink = isUser ? MessageFrame.userInk(context) : null;
    final dim = ink?.withValues(alpha: 0.85) ?? MemoTheme.of(context).textDim;
    // The row layout already shows the time in its name line.
    final showTime = MemoTheme.design.messages != MessageLayout.rows;

    return MessageFrame(
      isUser: isUser,
      time: widget.message.timestamp,
      wrap: (message) => MouseRegion(
        onEnter: (_) => setState(() => _hovering = true),
        onExit: (_) => setState(() => _hovering = false),
        child: GestureDetector(
          onSecondaryTapDown: (details) => _tapPosition = details.globalPosition,
          onSecondaryTap: () => _showMenuAt(_tapPosition),
          onLongPressStart: (details) => _showMenuAt(details.globalPosition),
          child: message,
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (!isUser && widget.message.routeModel.isNotEmpty)
            _ModelRouteLabel(
              route: ModelRoute(widget.message.routeProvider, widget.message.routeModel),
            ),
          if (!isUser && widget.message.hasThinking)
            _ThinkingToggle(
              thinking: widget.message.thinking!,
              expanded: _thinkingExpanded,
              onToggle: () => setState(
                () => _thinkingExpanded = !_thinkingExpanded,
              ),
            ),
          if (!isUser &&
              widget.message.agentEvents != null &&
              widget.message.agentEvents!.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: AgentTimeline(
                events: widget.message.agentEvents!,
                live: false,
                buildText: (ctx, text) => _MessageMarkdown(
                  data: text,
                  apiBaseUrl: widget.apiBaseUrl,
                ),
              ),
            ),
          if (widget.message.hasImage)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: ClipRRect(
                borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                child: ChatImage(path: widget.message.imagePath!),
              ),
            ),
          if (widget.message.hasFile)
            _FileChip(
              name: widget.message.fileLabel,
              readPercent: widget.message.fileReadPercent,
              ink: ink,
              gap: widget.message.content.isNotEmpty,
            ),
          if (widget.message.content.isNotEmpty)
            _MessageMarkdown(
              data: widget.message.content,
              apiBaseUrl: widget.apiBaseUrl,
              isUser: isUser,
            ),
          if (!isUser && widget.message.agentEvents != null)
            for (final turn
                in fileChangesByTurn(widget.message.agentEvents!).entries)
              ChangesCard(
                key: ValueKey('changes-${turn.key}'),
                turnId: turn.key,
                files: turn.value,
              ),
          const SizedBox(height: 4),
          _actions(context, isUser: isUser, showTime: showTime, color: dim),
        ],
      ),
    );
  }

  /// The quiet row under a message. It always takes its place, so that the text
  /// does not move when it appears: under the pointer, for the keyboard, on the
  /// newest message and on touch devices all the time.
  Widget _actions(
    BuildContext context, {
    required bool isUser,
    required bool showTime,
    required Color color,
  }) {
    final visible =
        _hovering || _focused || widget.isLast || isTouchDevice(context);
    final sent = DateTime.tryParse(widget.message.sentAt) == null
        ? ''
        : L10n.t('message_sent_at', {'time': widget.message.sentAt});
    final time = Tooltip(
      message: [sent, if (!isUser) _stats].where((s) => s.isNotEmpty).join('\n'),
      child: Text(
        widget.message.timestamp,
        style: TextStyle(fontSize: 10, color: color),
      ),
    );
    return Focus(
      canRequestFocus: false,
      skipTraversal: true,
      onFocusChange: (focused) => setState(() => _focused = focused),
      child: Wrap(
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          if (showTime && isUser)
            Padding(padding: const EdgeInsets.only(right: 4), child: time),
          Opacity(
            opacity: visible ? 1 : 0,
            alwaysIncludeSemantics: true,
            child: Wrap(
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                if (!isUser && widget.message.content.isNotEmpty)
                  MessageActionButton(
                    key: const Key('message_copy'),
                    icon: const Icon(Icons.copy),
                    tooltip: L10n.t('copy'),
                    color: color,
                    onTap: (_) => _copy(),
                  ),
                if (_canAskAgain)
                  MessageActionButton(
                    key: const Key('message_ask_again'),
                    icon: const Icon(Icons.refresh),
                    tooltip: L10n.t(isUser ? 'ask_again' : 'ask_again_hint'),
                    color: color,
                    onTap: (_) => widget.onAskAgain?.call(widget.index),
                  ),
                if (!isUser && widget.message.memoryUsed > 0)
                  MessageActionButton(
                    key: const Key('message_memories'),
                    icon: SvgPicture.asset(
                      'lib/icon/slash/brain.svg',
                      width: 14,
                      height: 14,
                      colorFilter: ColorFilter.mode(color, BlendMode.srcIn),
                    ),
                    label: '${widget.message.memoryUsed}',
                    tooltip: L10n.t('memory_used_tooltip', {
                      'n': '${widget.message.memoryUsed}',
                    }),
                    color: color,
                    onTap: widget.onShowMemories == null || widget.message.localOnly
                        ? null
                        : (_) => widget.onShowMemories?.call(widget.index),
                  ),
                MessageActionButton(
                  key: const Key('message_more'),
                  icon: const Icon(Icons.more_horiz),
                  tooltip: L10n.t('message_actions'),
                  color: color,
                  onTap: _showMenuAt,
                ),
                if (showTime && !isUser)
                  Padding(padding: const EdgeInsets.only(left: 6), child: time),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

/// Streaming assistant bubble — rendered while tokens arrive.
/// No animations (no FadeTransition) to avoid jank on every chunk.
class _StreamingBubble extends StatefulWidget {
  final String content;
  final String thinking;
  final List<AgentEvent>? agentEvents;
  final String narration;
  // CLI providers (Claude Code, ...) can go quiet for a long stretch between
  // content chunks — running a tool, thinking — with no event Memo can see
  // to explain the gap (yapacam.md §5: opaque by design). Normal providers
  // stream near-continuously once started, so the working cue disappearing
  // once real content shows up reads fine there; for a CLI turn it read as
  // "finished" when it was still very much working, with the only clue
  // being the send button still showing stop. Keep the cue visible
  // alongside content for CLI turns instead of hiding it after first token.
  final bool keepWorkingCue;
  final String apiBaseUrl;
  final StreamTiming? timing;
  final String statusText;
  final ModelRoute? modelRoute;

  const _StreamingBubble({
    required this.content,
    this.thinking = '',
    this.agentEvents,
    this.narration = '',
    this.keepWorkingCue = false,
    required this.apiBaseUrl,
    this.timing,
    this.statusText = '',
    this.modelRoute,
  });

  @override
  State<_StreamingBubble> createState() => _StreamingBubbleState();
}

class _StreamingBubbleState extends State<_StreamingBubble> {
  // Open while the model is thinking so the person can follow it live; the
  // saved message (a different widget) starts collapsed.
  bool _thinkingExpanded = true;

  @override
  Widget build(BuildContext context) {
    return MessageFrame(
      isUser: false,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (widget.modelRoute != null) _ModelRouteLabel(route: widget.modelRoute!),
          if (widget.thinking.isNotEmpty)
            _ThinkingToggle(
              thinking: widget.thinking,
              expanded: _thinkingExpanded,
              onToggle: () => setState(
                () => _thinkingExpanded = !_thinkingExpanded,
              ),
            ),
          // What the turn has done so far, in order: the model's words between
          // steps and the tools it ran, then the text it is writing right now.
          AgentTimeline(
            events: widget.agentEvents ?? const [],
            liveNarration: widget.narration,
            live: true,
            buildText: (ctx, text) => _MessageMarkdown(
              data: text,
              apiBaseUrl: widget.apiBaseUrl,
            ),
          ),
          if (widget.content.isNotEmpty)
            _MessageMarkdown(
              data: widget.content,
              apiBaseUrl: widget.apiBaseUrl,
            ),
          // The live progress line replaces the plain working cue whenever
          // timing is known: it keeps moving (phase + elapsed) for the whole
          // turn, including the long gap after a tool finished while the model
          // works out its next step.
          if (widget.timing != null)
            StreamProgressLine(
              timing: widget.timing!,
              generatedChars: widget.content.length + widget.thinking.length,
              phase: streamPhaseLabel(
                events: widget.agentEvents,
                statusText: widget.statusText,
                // The model's current step counts as "writing" even while it
                // is still narration, not the answer.
                content: widget.content.isNotEmpty
                    ? widget.content
                    : widget.narration,
              ),
            )
          else if ((widget.agentEvents == null || widget.agentEvents!.isEmpty) &&
              (widget.content.isEmpty || widget.keepWorkingCue))
            // No live tool activity and no content yet — show an animated cue
            // so the wait feels alive. Normally skipped once content is
            // streaming (dots next to growing text would be redundant) —
            // except for CLI turns, which can go quiet mid-reply with no other
            // signal that it's still working (see keepWorkingCue's doc comment).
            const _AgentWorkingIndicator(),
        ],
      ),
    );
  }
}

/// Collapsible thinking section shown inside assistant message bubbles.
class _ThinkingToggle extends StatelessWidget {
  final String thinking;
  final bool expanded;
  final VoidCallback onToggle;

  const _ThinkingToggle({
    required this.thinking,
    required this.expanded,
    required this.onToggle,
  });

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: EdgeInsets.only(bottom: 8),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          // Toggle pill
          GestureDetector(
            onTap: onToggle,
            child: Container(
              padding: EdgeInsets.symmetric(horizontal: 10, vertical: 5),
              decoration: BoxDecoration(
                color: MemoTheme.of(context).bgElement,
                borderRadius: BorderRadius.circular(8),
                border: Border.all(color: MemoTheme.of(context).borderSoft),
              ),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Icon(
                    expanded ? Icons.expand_more : Icons.chevron_right,
                    size: 16,
                    color: MemoTheme.of(context).textMuted,
                  ),
                  SizedBox(width: 4),
                  Text(
                    expanded ? L10n.t('thinking_hide') : L10n.t('thinking_show'),
                    style: TextStyle(
                      fontSize: 12,
                      fontWeight: FontWeight.w500,
                      color: MemoTheme.of(context).textMuted,
                    ),
                  ),
                ],
              ),
            ),
          ),

          // Expanded thinking content
          if (expanded) ...[
            SizedBox(height: 8),
            Container(
              width: double.infinity,
              padding: EdgeInsets.all(10),
              decoration: BoxDecoration(
                color: MemoTheme.of(context).bgElement.withValues(alpha: 0.4),
                borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
                border: Border.all(color: MemoTheme.of(context).borderSoft),
              ),
              child: SelectableText(
                thinking,
                style: TextStyle(
                  fontSize: 13,
                  height: 1.5,
                  color: MemoTheme.of(context).textMuted,
                  fontStyle: FontStyle.italic,
                ),
              ),
            ),
            SizedBox(height: 8),
          ],
        ],
      ),
    );
  }
}

/// A calm, looping "working" cue shown at the bottom of the streaming bubble.
/// Three bronze dots breathe in sequence — enough motion to signal "Memo is
/// still working" and inspire confidence during long Orchestra/agent turns,
/// without the jank of animating on every token.
class _AgentWorkingIndicator extends StatefulWidget {
  const _AgentWorkingIndicator();

  @override
  State<_AgentWorkingIndicator> createState() => _AgentWorkingIndicatorState();
}

class _AgentWorkingIndicatorState extends State<_AgentWorkingIndicator>
    with SingleTickerProviderStateMixin {
  late final AnimationController _controller;

  @override
  void initState() {
    super.initState();
    _controller = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 1100),
    )..repeat();
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Padding(
      padding: const EdgeInsets.only(top: 10),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          AnimatedBuilder(
            animation: _controller,
            builder: (context, _) {
              return Row(
                mainAxisSize: MainAxisSize.min,
                children: List.generate(3, (i) {
                  // Each dot peaks at a staggered phase of the loop.
                  final phase = (_controller.value - i * 0.18) % 1.0;
                  final t = (1 - (phase - 0.5).abs() * 2).clamp(0.0, 1.0);
                  return Padding(
                    padding: const EdgeInsets.only(right: 4),
                    child: Container(
                      width: 6,
                      height: 6,
                      decoration: BoxDecoration(
                        shape: BoxShape.circle,
                        color: Color.lerp(
                          MemoTheme.accent.withValues(alpha: 0.25),
                          MemoTheme.accent,
                          t,
                        ),
                      ),
                    ),
                  );
                }),
              );
            },
          ),
          const SizedBox(width: 8),
          Text(
            L10n.t('memo_working'),
            style: TextStyle(
              fontSize: 12,
              fontStyle: FontStyle.italic,
              color: c.textMuted,
            ),
          ),
        ],
      ),
    );
  }
}

class _TypingIndicator extends StatelessWidget {
  final String statusText;
  final StreamTiming? timing;
  const _TypingIndicator({this.statusText = '', this.timing});

  @override
  Widget build(BuildContext context) {
    return MessageFrame(
      isUser: false,
      child: timing != null
          ? StreamProgressLine(
              timing: timing!,
              phase: streamPhaseLabel(statusText: statusText),
            )
          : Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                SizedBox(
                  width: 14,
                  height: 14,
                  child: CircularProgressIndicator(
                    strokeWidth: 2,
                    color: MemoTheme.accent,
                  ),
                ),
                const SizedBox(width: 10),
                Flexible(
                  child: Text(
                    statusText.isEmpty
                        ? L10n.t('thinking')
                        : streamPhaseLabel(statusText: statusText),
                    style: TextStyle(
                      fontSize: 13,
                      fontStyle: FontStyle.italic,
                      color: MemoTheme.of(context).textMuted,
                    ),
                  ),
                ),
              ],
            ),
    );
  }
}

class _ModelRouteLabel extends StatelessWidget {
  final ModelRoute route;
  const _ModelRouteLabel({required this.route});
  @override
  Widget build(BuildContext context) {
    final label = L10n.t('auto_route_used', {'provider': route.provider, 'model': route.model});
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Tooltip(
        message: label,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.auto_awesome_outlined, size: 13, color: MemoTheme.accent),
            const SizedBox(width: 6),
            Flexible(
              child: Text(
                label,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11, color: MemoTheme.of(context).textMuted),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
