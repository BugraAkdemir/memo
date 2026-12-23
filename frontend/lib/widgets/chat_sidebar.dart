import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/theme.dart';
import '../models/chat.dart';
import '../providers/chat_provider.dart';

/// Chat sidebar — chat list, new chat, incognito toggle.
class ChatSidebar extends ConsumerWidget {
  const ChatSidebar({super.key, this.onChatSelected});

  /// Called after a chat is opened or created — used by AppShell's mobile
  /// drawer to also switch to the Chat tab and close itself, since this
  /// widget only ever sets the globally-shared active chat and has no idea
  /// which tab (if any) is currently showing it.
  final VoidCallback? onChatSelected;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final chatListAsync = ref.watch(chatListProvider);
    final activeChatAsync = ref.watch(activeChatIdProvider);
    final isIncognito = ref.watch(incognitoProvider);
    final runningCLIChats = ref.watch(runningCLIChatsProvider).valueOrNull ?? const {};
    final finishedCLIChats = ref.watch(cliJustFinishedChatsProvider);
    final streamingChats = ref.watch(streamingChatsProvider).valueOrNull ?? const {};
    final finishedStreamingChats = ref.watch(streamingJustFinishedChatsProvider);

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
            padding:  EdgeInsets.all(12),
            child: Row(
              children: [
                Expanded(
                  child: _ActionButton(
                    icon: Icons.add,
                    label: L10n.t('new_chat'),
                    onTap: () async {
                      // Everything is read before the first wait: the drawer that
                      // holds this list may be closed by then.
                      final notifier = ref.read(chatListProvider.notifier);
                      final active = ref.read(activeChatIdProvider.notifier);
                      if (isIncognito) {
                        await ref.read(incognitoProvider.notifier).toggle();
                      }
                      final id = await notifier.createNew();
                      active.switchTo(id);
                      onChatSelected?.call();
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

          if (!onSheet) const Divider(height: 1),

          // ─── Chat List ─────────────────────────────
          Expanded(
            child: chatListAsync.when(
              loading: () =>  Center(
                child: CircularProgressIndicator(
                  color: MemoTheme.accent,
                  strokeWidth: 2,
                ),
              ),
              error: (e, _) => Center(
                child: Padding(
                  padding:  EdgeInsets.all(16),
                  child: Text(
                    L10n.t('connection_error'),
                    style: TextStyle(color: MemoTheme.of(context).textDim, fontSize: 13),
                    textAlign: TextAlign.center,
                  ),
                ),
              ),
              data: (chats) {
                // Every chat shows here, including ones created from the CLI
                // (always tagged isAgentChat since it always passes a project
                // path) — otherwise CLI chat history is invisible in the GUI
                // outside the separate, agent-only "Ajan" tab. That tab keeps
                // its own filtered view; this is just no longer exclusive.
                final normalChats = chats;
                if (normalChats.isEmpty) {
                  return Center(
                    child: Padding(
                      padding:  EdgeInsets.all(24),
                      child: Text(
                        L10n.t('no_chats'),
                        style: TextStyle(
                          color: MemoTheme.of(context).textDim,
                          fontSize: 13,
                        ),
                      ),
                    ),
                  );
                }

                final activeId = activeChatAsync.valueOrNull ?? '';

                return ListView.builder(
                  padding:  EdgeInsets.symmetric(vertical: 4),
                  itemCount: normalChats.length,
                  itemBuilder: (context, index) {
                    final chat = normalChats[index];
                    final isActive = chat.id == activeId && !isIncognito;
                    return _ChatListItem(
                      chat: chat,
                      isActive: isActive,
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
                      onTap: (id) {
                        // Incognito is off before the other chat opens, not
                        // some time during it.
                        final active = ref.read(activeChatIdProvider.notifier);
                        if (isIncognito) {
                          final leaving = ref.read(incognitoProvider.notifier).toggle();
                          leaving.then((_) => active.switchTo(id));
                        } else {
                          active.switchTo(id);
                        }
                        ref.read(cliJustFinishedChatsProvider.notifier).markSeen(id);
                        ref.read(streamingJustFinishedChatsProvider.notifier).markSeen(id);
                        onChatSelected?.call();
                      },
                      onDelete: (id) async {
                        ref
                            .read(chatListProvider.notifier)
                            .delete(id);
                      },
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

          // ─── Status Bar ────────────────────────────
           _SidebarStatusBar(),
        ],
      ),
    );
  }
}

class _ChatListItem extends StatefulWidget {
  final ChatSession chat;
  final bool isActive;
  final bool isCLIRunning;
  final bool isCLIFinished;
  final ValueChanged<String> onTap;
  final ValueChanged<String> onDelete;
  final ValueChanged<String> onRename;

   const _ChatListItem({
    required this.chat,
    required this.isActive,
    this.isCLIRunning = false,
    this.isCLIFinished = false,
    required this.onTap,
    required this.onDelete,
    required this.onRename,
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
                          if (design.sidebarDetails) ...[
                            const SizedBox(height: 2),
                            Text(
                              L10n.t('message_count_short', {'count': '${widget.chat.msgCount}', 'date': widget.chat.updatedAt}),
                              style: TextStyle(fontSize: 11, color: c.textDim),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ],
                        ],
                      ),
              ),
              if ((_hovering || widget.isActive) && !_isEditing)
                _RowIconButton(
                  icon: Icons.close,
                  color: inverted ? c.textInverse : c.textDim,
                  tooltip: L10n.t('delete'),
                  onTap: () => widget.onDelete(widget.chat.id),
                ),
              if (_isEditing)
                Row(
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
      if (value == 'rename') {
        _startEditing();
      } else if (value == 'delete') {
        _confirmDelete(context);
      }
    });
  }

  Future<void> _confirmDelete(BuildContext context) async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: MemoTheme.of(context).bgPanel,
        title:  Text(L10n.t('delete_chat_title')),
        content: Text(L10n.t('delete_chat_confirm_name', {'title': widget.chat.title})),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(L10n.t('cancel')),
          ),
          TextButton(
            onPressed: () => Navigator.pop(ctx, true),
            style: TextButton.styleFrom(foregroundColor: MemoTheme.red),
            child:  Text(L10n.t('delete')),
          ),
        ],
      ),
    );
    if (confirmed == true) {
      widget.onDelete(widget.chat.id);
    }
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
              Text(
                label,
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: FontWeight.w500,
                  color: MemoTheme.of(context).textMuted,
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
          Text(
            connAsync.when(
              loading: () => '...',
              error: (_, _) => L10n.t('connection_error'),
              data: (connected) =>
                  connected ? L10n.t('engine_status') : L10n.t('connection_error'),
            ),
            style: TextStyle(fontSize: 11, color: MemoTheme.of(context).textDim),
          ),
        ],
      ),
    );
  }
}
