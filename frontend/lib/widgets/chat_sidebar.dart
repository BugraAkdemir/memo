import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/friendly_error.dart';
import '../core/l10n.dart';
import '../core/text_fold.dart';
import '../core/theme.dart';
import '../models/chat.dart';
import '../models/chat_groups.dart';
import '../models/memory_lifecycle.dart';
import '../providers/chat_provider.dart';
import 'memory/delete_chat_dialog.dart';

/// Opens the chat a person picked from a list. Incognito is off before the other
/// chat opens, not some time during it.
Future<void> openChat(WidgetRef ref, String id) async {
  // Everything is read before the first wait: the drawer that holds the list may
  // be closed by then.
  final active = ref.read(activeChatIdProvider.notifier);
  final incognito = ref.read(incognitoProvider.notifier);
  final leavesIncognito = ref.read(incognitoProvider);
  final error = ref.read(errorMessageProvider.notifier);
  ref.read(cliJustFinishedChatsProvider.notifier).markSeen(id);
  ref.read(streamingJustFinishedChatsProvider.notifier).markSeen(id);
  try {
    if (leavesIncognito) await incognito.toggle();
    await active.switchTo(id);
  } catch (e) {
    error.state = L10n.t('switch_failed', {'e': FriendlyError.describeGeneric(e)});
  }
}

/// The "New Chat" button, for every place that has one.
Future<void> startNewChat(WidgetRef ref) async {
  final list = ref.read(chatListProvider.notifier);
  final active = ref.read(activeChatIdProvider.notifier);
  final incognito = ref.read(incognitoProvider.notifier);
  final leavesIncognito = ref.read(incognitoProvider);
  final error = ref.read(errorMessageProvider.notifier);
  try {
    if (leavesIncognito) await incognito.toggle();
    await active.switchTo(await list.createNew());
  } catch (e) {
    error.state = L10n.t('switch_failed', {'e': FriendlyError.describeGeneric(e)});
  }
}

/// Chat sidebar — new chat, incognito toggle, search and the chat list.
class ChatSidebar extends ConsumerStatefulWidget {
  const ChatSidebar({super.key, this.onChatSelected});

  /// Called after a chat is opened or created — used by AppShell's mobile
  /// drawer to also switch to the Chat tab and close itself, since this
  /// widget only ever sets the globally-shared active chat and has no idea
  /// which tab (if any) is currently showing it.
  final VoidCallback? onChatSelected;

  @override
  ConsumerState<ChatSidebar> createState() => _ChatSidebarState();
}

class _ChatSidebarState extends ConsumerState<ChatSidebar> {
  final _search = TextEditingController();
  Timer? _searchPause;
  int _searchGen = 0;

  /// Chats in which a message matches; null while the server has not answered
  /// for what is typed now.
  List<ChatSearchHit>? _hits;

  /// The list's own place for the "Undo" message: next to the row that went, on
  /// top of the phone's drawer, and never over the text field of the chat.
  final _messages = GlobalKey<ScaffoldMessengerState>();

  String get _query => _search.text.trim();

  @override
  void dispose() {
    _searchPause?.cancel();
    _search.dispose();
    super.dispose();
  }

  void _onSearchChanged(String _) {
    _searchPause?.cancel();
    final gen = ++_searchGen;
    setState(() => _hits = null);
    final query = _query;
    if (query.length < 2) return;
    // Titles are filtered at once; the messages are asked for when the person
    // stops typing for a moment.
    _searchPause = Timer(const Duration(milliseconds: 250), () async {
      List<ChatSearchHit> hits;
      try {
        hits = await ref.read(apiClientProvider).searchChats(query);
      } catch (e) {
        debugPrint('chat: search failed: ${FriendlyError.describeGeneric(e)}');
        hits = const [];
      }
      if (!mounted || gen != _searchGen) return;
      setState(() => _hits = hits);
    });
  }

  void _clearSearch() {
    _search.clear();
    _onSearchChanged('');
  }

  void _open(String id) {
    unawaited(openChat(ref, id));
    widget.onChatSelected?.call();
  }

  /// Chats whose bin was pressed and that are not deleted yet.
  final _deleting = <String>{};

  /// Deletes at once and offers Undo. When Memo kept something of the chat it asks
  /// first: whether to forget that too is a choice only the person can make.
  Future<void> _delete(ChatSession chat) async {
    if (!_deleting.add(chat.id)) return;
    var forget = false;
    try {
      final kept = await _keptOf(chat.id);
      if (!mounted) return;
      if (!kept.isEmpty) {
        final answer = await showDialog<bool>(
          context: context,
          builder: (_) => DeleteChatDialog(
            chatId: chat.id,
            title: chat.title,
            kept: kept,
          ),
        );
        if (answer == null || !mounted) return;
        forget = answer;
      }
    } finally {
      _deleting.remove(chat.id);
    }
    unawaited(ref
        .read(chatDeletionProvider.notifier)
        .remove(chat.id, forgetMemories: forget));
    final count = ref.read(chatDeletionProvider).length;
    _messages.currentState
      ?..removeCurrentSnackBar()
      ..showSnackBar(SnackBar(
        content: Text(count == 1
            ? L10n.t('chat_deleted')
            : L10n.t('chats_deleted', {'count': '$count'})),
        duration: ChatDeletionNotifier.undoTime,
        persist: false,
        action: SnackBarAction(
          label: L10n.t('chat_undo'),
          textColor: MemoTheme.accent,
          onPressed: () => ref.read(chatDeletionProvider.notifier).undo(),
        ),
      ));
  }

  /// What Memo keeps of the chat. Only an extra question depends on it: when it
  /// cannot be asked, the chat can still be deleted.
  Future<ChatMemories> _keptOf(String id) async {
    try {
      return await ref
          .read(apiClientProvider)
          .memoriesFromChat(id)
          .timeout(const Duration(seconds: 2));
    } catch (_) {
      return const ChatMemories();
    }
  }

  /// What the list shows, top to bottom.
  List<_Entry> _entries(List<ChatSession> chats) {
    final now = DateTime.now();
    final query = _query;
    if (query.isEmpty) {
      return [
        for (final group in groupChats(chats, now)) ...[
          _Heading(L10n.t(group.kind.labelKey)),
          for (final chat in group.chats)
            _ChatEntry(chat, chatDateLabel(chat, now, under: group.kind)),
        ],
      ];
    }
    final needle = foldLetters(query);
    final byTitle = [
      for (final chat in chats)
        if (foldLetters(chat.title).contains(needle)) chat,
    ];
    final shown = {for (final chat in byTitle) chat.id};
    final listed = {for (final chat in chats) chat.id: chat};
    final byMessage = [
      for (final hit in _hits ?? const <ChatSearchHit>[])
        if (!shown.contains(hit.chatId) && listed[hit.chatId] != null)
          _ChatEntry(
            listed[hit.chatId]!,
            chatDateLabel(listed[hit.chatId]!, now),
            snippet: hit.snippet,
          ),
    ];
    return [
      for (final chat in byTitle) _ChatEntry(chat, chatDateLabel(chat, now)),
      if (byMessage.isNotEmpty) _Heading(L10n.t('chat_search_in_messages')),
      ...byMessage,
    ];
  }

  @override
  Widget build(BuildContext context) {
    final chatListAsync = ref.watch(chatListProvider);
    final activeChatAsync = ref.watch(activeChatIdProvider);
    final isIncognito = ref.watch(incognitoProvider);
    final deleted = ref.watch(chatDeletionProvider);
    final runningCLIChats = ref.watch(runningCLIChatsProvider).valueOrNull ?? const {};
    final finishedCLIChats = ref.watch(cliJustFinishedChatsProvider);
    final streamingChats = ref.watch(streamingChatsProvider).valueOrNull ?? const {};
    final finishedStreamingChats = ref.watch(streamingJustFinishedChatsProvider);

    // Nothing is left to undo.
    ref.listen<Set<String>>(chatDeletionProvider, (_, next) {
      if (next.isEmpty) _messages.currentState?.hideCurrentSnackBar();
    });

    final c = MemoTheme.of(context);
    final design = MemoTheme.design;
    // The page design has no panels: the list sits on the same sheet.
    final onSheet = design.messages == MessageLayout.page;
    return Container(
      width: design.sidebarWidth,
      clipBehavior: c.floating ? Clip.antiAlias : Clip.none,
      decoration: c.floating
          ? BoxDecoration(
              color: c.bgPanel,
              borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
              border: Border.all(color: c.borderSoft),
              boxShadow: MemoTheme.shadowLg,
            )
          : BoxDecoration(
              color: onSheet ? c.bgApp : c.bgPanel,
              border: onSheet
                  ? null
                  : Border(right: BorderSide(color: c.borderSoft)),
            ),
      child: Column(
        children: [
          // ─── New Chat + Incognito ──────────────────
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 12, 12, 8),
            child: Row(
              children: [
                Expanded(
                  child: _ActionButton(
                    icon: Icons.add,
                    label: L10n.t('new_chat'),
                    onTap: () {
                      final selected = widget.onChatSelected;
                      startNewChat(ref).then((_) => selected?.call());
                    },
                  ),
                ),
                 SizedBox(width: 8),
                _IconActionButton(
                  icon: isIncognito
                      ? Icons.visibility_off
                      : Icons.visibility_off_outlined,
                  tooltip: L10n.t('incognito_mode'),
                  isActive: isIncognito,
                  onTap: () {
                    ref.read(incognitoProvider.notifier).toggle();
                  },
                ),
              ],
            ),
          ),

          // ─── Search ────────────────────────────────
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 0, 12, 10),
            child: _SearchField(
              controller: _search,
              onChanged: _onSearchChanged,
              onClear: _clearSearch,
              onSubmitted: () {
                final chats = (ref.read(chatListProvider).valueOrNull ?? const <ChatSession>[])
                    .where((chat) => !ref.read(chatDeletionProvider).contains(chat.id))
                    .toList();
                final first = _entries(chats).whereType<_ChatEntry>().firstOrNull;
                if (_query.isNotEmpty && first != null) _open(first.chat.id);
              },
            ),
          ),

          if (!onSheet) const Divider(height: 1),

          // ─── Chat List ─────────────────────────────
          Expanded(
            child: ScaffoldMessenger(
              key: _messages,
              child: Scaffold(
                backgroundColor: Colors.transparent,
                primary: false,
                resizeToAvoidBottomInset: false,
                body: chatListAsync.when(
                  // A refresh keeps the list (and where it was scrolled to).
                  skipLoadingOnReload: true,
                  loading: () =>  Center(
                    child: CircularProgressIndicator(
                      color: MemoTheme.accent,
                      strokeWidth: 2,
                    ),
                  ),
                  error: (e, _) => _note(L10n.t('connection_error')),
                  data: (allChats) {
                    // Every chat shows here, including ones created from the CLI
                    // (always tagged isAgentChat since it always passes a project
                    // path) — otherwise CLI chat history is invisible in the GUI.
                    final chats = [
                      for (final chat in allChats)
                        if (!deleted.contains(chat.id)) chat,
                    ];
                    if (chats.isEmpty) return _note(L10n.t('no_chats'));

                    final entries = _entries(chats);
                    if (entries.isEmpty) {
                      final searching = _query.length >= 2 && _hits == null;
                      return searching
                          ? const SizedBox.shrink()
                          : _note(L10n.t('chat_search_none'));
                    }

                    final activeId = activeChatAsync.valueOrNull ?? '';
                    return ListView.builder(
                      padding: const EdgeInsets.only(top: 4, bottom: 8),
                      itemCount: entries.length,
                      itemBuilder: (context, index) {
                        final entry = entries[index];
                        if (entry is _Heading) return _GroupHeading(entry.label);
                        final item = entry as _ChatEntry;
                        final chat = item.chat;
                        return _ChatListItem(
                          key: ValueKey(chat.id),
                          chat: chat,
                          dateLabel: item.date,
                          snippet: item.snippet,
                          query: _query,
                          isActive: chat.id == activeId && !isIncognito,
                          // Combined "busy"/"just finished" signal — a chat can
                          // be working for several different reasons (a CLI
                          // job, an ordinary agent turn from a Self-Driving
                          // task worker or a WhatsApp/Telegram bridge reply,
                          // another browser tab) and the sidebar shows one
                          // indicator regardless of which.
                          isCLIRunning: runningCLIChats.contains(chat.id) ||
                              streamingChats.contains(chat.id),
                          isCLIFinished: finishedCLIChats.contains(chat.id) ||
                              finishedStreamingChats.contains(chat.id),
                          onTap: _open,
                          onDelete: (_) => _delete(chat),
                          onTogglePin: () => ref
                              .read(chatListProvider.notifier)
                              .setPinned(chat.id, !chat.pinned),
                          onRename: (title) async {
                            ref
                                .read(chatListProvider.notifier)
                                .rename(chat.id, title);
                          },
                        );
                      },
                    );
                  },
                ),
              ),
            ),
          ),

          // ─── Status Bar ────────────────────────────
           _SidebarStatusBar(),
        ],
      ),
    );
  }

  Widget _note(String text) => Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Text(
            text,
            style: TextStyle(color: MemoTheme.of(context).textDim, fontSize: 13),
            textAlign: TextAlign.center,
          ),
        ),
      );
}

/// A line of the chat list: a heading or a chat.
sealed class _Entry {
  const _Entry();
}

class _Heading extends _Entry {
  final String label;
  const _Heading(this.label);
}

class _ChatEntry extends _Entry {
  final ChatSession chat;
  final String date;

  /// The piece of a message that was found by a search.
  final String? snippet;
  const _ChatEntry(this.chat, this.date, {this.snippet});
}

class _GroupHeading extends StatelessWidget {
  final String label;
  const _GroupHeading(this.label);

  @override
  Widget build(BuildContext context) {
    // On one line with the titles below it: rows are inset cards except in the
    // flat designs, where they are as wide as the list.
    final flat = !MemoTheme.design.shadows;
    return Padding(
      padding: EdgeInsets.fromLTRB(flat ? 12 : 20, 10, 12, 4),
      child: Semantics(
        header: true,
        child: Text(
          label,
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(
            fontSize: 11,
            fontWeight: FontWeight.w600,
            color: MemoTheme.of(context).textDim,
          ),
        ),
      ),
    );
  }
}

class _SearchField extends StatelessWidget {
  final TextEditingController controller;
  final ValueChanged<String> onChanged;
  final VoidCallback onClear;
  final VoidCallback onSubmitted;

  const _SearchField({
    required this.controller,
    required this.onChanged,
    required this.onClear,
    required this.onSubmitted,
  });

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    OutlineInputBorder border(BorderSide side) => OutlineInputBorder(
          borderRadius: BorderRadius.circular(MemoTheme.radiusSm),
          borderSide: side,
        );
    return CallbackShortcuts(
      bindings: {const SingleActivator(LogicalKeyboardKey.escape): onClear},
      child: TextField(
        key: const Key('chat_search_field'),
        controller: controller,
        onChanged: onChanged,
        onSubmitted: (_) => onSubmitted(),
        textInputAction: TextInputAction.search,
        style: TextStyle(fontSize: 13, color: c.textMain),
        decoration: InputDecoration(
          isDense: true,
          hintText: L10n.t('chat_search_hint'),
          hintStyle: TextStyle(fontSize: 13, color: c.textDim),
          hintMaxLines: 1,
          prefixIcon: Icon(Icons.search_rounded, size: 16, color: c.textDim),
          prefixIconConstraints: const BoxConstraints(minWidth: 32, minHeight: 32),
          suffixIcon: controller.text.isEmpty
              ? null
              : IconButton(
                  icon: Icon(Icons.close, size: 15, color: c.textDim),
                  tooltip: L10n.t('chat_search_clear'),
                  padding: EdgeInsets.zero,
                  constraints: const BoxConstraints.tightFor(width: 32, height: 32),
                  style: IconButton.styleFrom(tapTargetSize: MaterialTapTargetSize.shrinkWrap),
                  onPressed: onClear,
                ),
          suffixIconConstraints: const BoxConstraints(minWidth: 32, minHeight: 32),
          contentPadding: const EdgeInsets.symmetric(vertical: 9),
          filled: true,
          fillColor: c.bgElement,
          border: border(BorderSide.none),
          enabledBorder: border(BorderSide.none),
          focusedBorder: border(BorderSide(color: MemoTheme.accent, width: 1.5)),
        ),
      ),
    );
  }
}

/// [text] with the part that matches [query] in bold.
TextSpan _highlighted(String text, String query, TextStyle style) {
  final needle = foldLetters(query);
  final at = needle.isEmpty ? -1 : foldLetters(text).indexOf(needle);
  if (at < 0) return TextSpan(text: text, style: style);
  final end = at + needle.length;
  return TextSpan(style: style, children: [
    TextSpan(text: text.substring(0, at)),
    TextSpan(
      text: text.substring(at, end),
      style: const TextStyle(fontWeight: FontWeight.w700),
    ),
    TextSpan(text: text.substring(end)),
  ]);
}

class _ChatListItem extends StatefulWidget {
  final ChatSession chat;
  final String dateLabel;

  /// Found by a search in this chat's messages, with what was searched for.
  final String? snippet;
  final String query;
  final bool isActive;
  final bool isCLIRunning;
  final bool isCLIFinished;
  final ValueChanged<String> onTap;
  final void Function(String id) onDelete;
  final ValueChanged<String> onRename;
  final VoidCallback onTogglePin;

   const _ChatListItem({
    super.key,
    required this.chat,
    required this.dateLabel,
    this.snippet,
    this.query = '',
    required this.isActive,
    this.isCLIRunning = false,
    this.isCLIFinished = false,
    required this.onTap,
    required this.onDelete,
    required this.onRename,
    required this.onTogglePin,
  });

  @override
  State<_ChatListItem> createState() => _ChatListItemState();
}

class _ChatListItemState extends State<_ChatListItem> {
  bool _hovering = false;
  bool _isEditing = false;
  late TextEditingController _editController;
  late FocusNode _editFocusNode;
  Offset? _secondaryTapPosition;

  @override
  void initState() {
    super.initState();
    _editController = TextEditingController(text: widget.chat.title);
    _editFocusNode = FocusNode();
  }

  @override
  void didUpdateWidget(_ChatListItem old) {
    super.didUpdateWidget(old);
    if (!_isEditing) {
      _editController.text = widget.chat.title;
    }
  }

  @override
  void dispose() {
    _editController.dispose();
    _editFocusNode.dispose();
    super.dispose();
  }

  void _startEditing() {
    setState(() {
      _isEditing = true;
      _editController.text = widget.chat.title;
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      _editFocusNode.requestFocus();
    });
  }

  void _finishEditing() {
    final newTitle = _editController.text.trim();
    if (newTitle.isNotEmpty && newTitle != widget.chat.title) {
      widget.onRename(newTitle);
    }
    setState(() => _isEditing = false);
  }

  void _cancelEditing() {
    setState(() {
      _isEditing = false;
      _editController.text = widget.chat.title;
    });
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final design = MemoTheme.design;
    // Flat designs: full-width rows. The console inverts the open chat, like a
    // selected line in a terminal menu.
    final flat = !design.shadows;
    final inverted = widget.isActive && design.messages == MessageLayout.console;
    final titleColor = inverted
        ? c.textInverse
        : widget.isActive
            ? c.textMain
            : c.textSecondary;
    final detailStyle = TextStyle(fontSize: 11, color: inverted ? c.textInverse : c.textDim);
    return MouseRegion(
      onEnter: (_) => setState(() => _hovering = true),
      onExit: (_) => setState(() => _hovering = false),
      child: GestureDetector(
        onTap: _isEditing ? null : () => widget.onTap(widget.chat.id),
        onSecondaryTapDown: (details) {
          _secondaryTapPosition = details.globalPosition;
        },
        onSecondaryTap: _isEditing
            ? null
            : () => _showContextMenu(context),
        // Touch devices have no right-click: long-press opens the same
        // rename/delete menu. Without this, chats could not be renamed or
        // deleted at all on mobile/web-on-phone.
        onLongPressStart: _isEditing
            ? null
            : (details) {
                _secondaryTapPosition = details.globalPosition;
                _showContextMenu(context);
              },
        child: AnimatedContainer(
          duration:  Duration(milliseconds: 120),
          margin: flat
              ? EdgeInsets.zero
              : const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
          padding: EdgeInsets.symmetric(
            horizontal: 12,
            vertical: flat ? 6 : (design.sidebarDetails ? 10 : 8),
          ),
          decoration: BoxDecoration(
            color: inverted
                ? MemoTheme.accent
                : widget.isActive
                    ? MemoTheme.accentMuted
                    : (_hovering ? c.bgElement : Colors.transparent),
            borderRadius: flat ? null : BorderRadius.circular(MemoTheme.radiusSm),
            border: widget.isActive && design.messages == MessageLayout.bubbles
                ? Border.all(color: MemoTheme.accent.withValues(alpha: 0.3))
                : null,
          ),
          child: Row(
            children: [
              Expanded(
                child: _isEditing
                    ? SizedBox(
                        height: 30,
                        child: TextField(
                          controller: _editController,
                          focusNode: _editFocusNode,
                          style: TextStyle(
                            fontSize: 13,
                            color: MemoTheme.of(context).textMain,
                          ),
                          decoration: InputDecoration(
                            isDense: true,
                            contentPadding:  EdgeInsets.symmetric(
                              horizontal: 6,
                              vertical: 4,
                            ),
                            border: OutlineInputBorder(
                              borderRadius: BorderRadius.circular(4),
                              borderSide: BorderSide(
                                color: MemoTheme.accent,
                              ),
                            ),
                            focusedBorder: OutlineInputBorder(
                              borderRadius: BorderRadius.circular(4),
                              borderSide: BorderSide(
                                color: MemoTheme.accent,
                                width: 1.5,
                              ),
                            ),
                          ),
                          onSubmitted: (_) => _finishEditing(),
                          onTapOutside: (_) => _finishEditing(),
                          onChanged: (_) => setState(() {}),
                        ),
                      )
                    : Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Row(
                            children: [
                              if (widget.chat.pinned) ...[
                                Icon(
                                  Icons.push_pin,
                                  size: 12,
                                  color: inverted ? c.textInverse : c.textDim,
                                ),
                                const SizedBox(width: 5),
                              ],
                              // An agent (project) chat is marked, so one list can hold both kinds.
                              if (widget.chat.isAgentChat) ...[
                                Tooltip(
                                  message: L10n.t('agent_chat_marker'),
                                  child: Icon(Icons.smart_toy, size: 13, color: MemoTheme.green),
                                ),
                                const SizedBox(width: 6),
                              ],
                              Flexible(
                                child: Text(
                                  widget.chat.title,
                                  style: TextStyle(
                                    fontSize: 13,
                                    fontWeight: widget.isActive
                                        ? FontWeight.w600
                                        : FontWeight.w400,
                                    color: titleColor,
                                  ),
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                ),
                              ),
                              if (widget.isCLIRunning) ...[
                                const SizedBox(width: 6),
                                SizedBox(
                                  width: 10,
                                  height: 10,
                                  child: CircularProgressIndicator(
                                    strokeWidth: 1.5,
                                    valueColor: AlwaysStoppedAnimation(MemoTheme.accent),
                                  ),
                                ),
                              ] else if (widget.isCLIFinished) ...[
                                const SizedBox(width: 6),
                                Container(
                                  width: 7,
                                  height: 7,
                                  decoration: BoxDecoration(
                                    shape: BoxShape.circle,
                                    color: MemoTheme.green,
                                  ),
                                ),
                              ],
                            ],
                          ),
                          if (widget.snippet != null) ...[
                            const SizedBox(height: 2),
                            Text.rich(
                              _highlighted(widget.snippet!, widget.query, detailStyle),
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ] else if (design.sidebarDetails) ...[
                            const SizedBox(height: 2),
                            Text(
                              L10n.t('message_count_short', {'count': '${widget.chat.msgCount}', 'date': widget.dateLabel}),
                              style: detailStyle,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ],
                        ],
                      ),
              ),
              if ((_hovering || widget.isActive) && !_isEditing)
                _RowIconButton(
                  icon: Icons.delete_outline,
                  color: inverted ? c.textInverse : c.textDim,
                  tooltip: L10n.t('delete'),
                  onTap: () => widget.onDelete(widget.chat.id),
                ),
              if (_isEditing)
                // Part of the field: a tap outside it saves, so the cross
                // saved the name instead of dropping it.
                TextFieldTapRegion(
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      _RowIconButton(
                        icon: Icons.check,
                        color: MemoTheme.green,
                        onTap: _finishEditing,
                      ),
                      _RowIconButton(
                        icon: Icons.close,
                        color: MemoTheme.red,
                        onTap: _cancelEditing,
                      ),
                    ],
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }

  void _showContextMenu(BuildContext context) {
    final pos = _secondaryTapPosition ?? Offset.zero;
    showMenu<String>(
      context: context,
      position: RelativeRect.fromLTRB(
        pos.dx, pos.dy, pos.dx + 1, pos.dy + 1,
      ),
      items: [
        PopupMenuItem(
          value: 'pin',
          child: Row(
            children: [
              Icon(
                widget.chat.pinned ? Icons.push_pin : Icons.push_pin_outlined,
                size: 16,
                color: MemoTheme.of(context).textMain,
              ),
              const SizedBox(width: 8),
              Text(L10n.t(widget.chat.pinned ? 'chat_unpin' : 'chat_pin')),
            ],
          ),
        ),
        PopupMenuItem(
          value: 'rename',
          child: Row(
            children: [
              Icon(Icons.edit, size: 16, color: MemoTheme.of(context).textMain),
               SizedBox(width: 8),
               Text(L10n.t('rename')),
            ],
          ),
        ),
        PopupMenuItem(
          value: 'delete',
          child: Row(
            children: [
              Icon(Icons.delete, size: 16, color: MemoTheme.red),
               SizedBox(width: 8),
              Text(L10n.t('delete'), style: TextStyle(color: MemoTheme.red)),
            ],
          ),
        ),
      ],
    ).then((value) {
      if (!context.mounted) return;
      if (value == 'pin') {
        widget.onTogglePin();
      } else if (value == 'rename') {
        _startEditing();
      } else if (value == 'delete') {
        widget.onDelete(widget.chat.id);
      }
    });
  }
}

/// Compact but touch-sized icon button for the chat-row trailing actions
/// (delete / confirm-rename / cancel-rename). The visible glyph stays small
/// to suit the dense list, but the tap area is 32×32 so it is usable with a
/// finger, not just a mouse.
class _RowIconButton extends StatelessWidget {
  final IconData icon;
  final Color color;
  final VoidCallback onTap;
  final String? tooltip;

  const _RowIconButton({
    required this.icon,
    required this.color,
    required this.onTap,
    this.tooltip,
  });

  @override
  Widget build(BuildContext context) {
    final button = Material(
      type: MaterialType.transparency,
      child: InkResponse(
        onTap: onTap,
        radius: 18,
        child: SizedBox(
          width: 32,
          height: 32,
          child: Icon(icon, size: 16, color: color),
        ),
      ),
    );
    return tooltip == null
        ? button
        : Tooltip(message: tooltip!, child: button);
  }
}

class _ActionButton extends StatelessWidget {
  final IconData icon;
  final String label;
  final VoidCallback onTap;

   const _ActionButton({
    required this.icon,
    required this.label,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    return Material(
      color: MemoTheme.of(context).bgElement,
      borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
      child: InkWell(
        onTap: onTap,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        child: Container(
          padding:  EdgeInsets.symmetric(vertical: 10),
          child: Row(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              Icon(icon, size: 16, color: MemoTheme.of(context).textMuted),
               SizedBox(width: 6),
              Flexible(
                child: Text(
                  label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 13,
                    fontWeight: FontWeight.w500,
                    color: MemoTheme.of(context).textMuted,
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

class _IconActionButton extends StatelessWidget {
  final IconData icon;
  final String tooltip;
  final bool isActive;
  final VoidCallback onTap;

   const _IconActionButton({
    required this.icon,
    required this.tooltip,
    required this.isActive,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    return Tooltip(
      message: tooltip,
      child: Material(
        color: isActive
            ? MemoTheme.warmBrown.withValues(alpha: 0.15)
            : MemoTheme.of(context).bgElement,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        child: InkWell(
          onTap: onTap,
          borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
          child: SizedBox(
            width: 40,
            height: 40,
            child: Icon(
              icon,
              size: 18,
              color: isActive ? MemoTheme.warmBrown : MemoTheme.of(context).textDim,
            ),
          ),
        ),
      ),
    );
  }
}

class _SidebarStatusBar extends ConsumerWidget {
   const _SidebarStatusBar();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final connAsync = ref.watch(connectionStatusProvider);
    final c = MemoTheme.of(context);

    return Container(
      margin: c.floating ? const EdgeInsets.all(8) : EdgeInsets.zero,
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
      decoration: c.floating
          ? BoxDecoration(
              color: c.bgElement,
              borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
              border: Border.all(color: c.borderSoft),
            )
          : BoxDecoration(
              border: Border(top: BorderSide(color: c.borderSoft)),
            ),
      child: Row(
        children: [
          Container(
            width: 8,
            height: 8,
            decoration: BoxDecoration(
              shape: BoxShape.circle,
              color: connAsync.when(
                loading: () => MemoTheme.of(context).textDim,
                error: (_, _) => MemoTheme.red,
                data: (connected) =>
                    connected ? MemoTheme.green : MemoTheme.red,
              ),
            ),
          ),
           SizedBox(width: 8),
          Flexible(
            child: Text(
              connAsync.when(
                loading: () => '...',
                error: (_, _) => L10n.t('connection_error'),
                data: (connected) =>
                    connected ? L10n.t('engine_status') : L10n.t('connection_error'),
              ),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11, color: MemoTheme.of(context).textDim),
            ),
          ),
        ],
      ),
    );
  }
}
