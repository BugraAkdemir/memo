import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/foundation.dart' show defaultTargetPlatform;
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../core/l10n.dart';
import '../core/platform_capabilities.dart';
import '../core/text_fold.dart';
import '../core/theme.dart';
import '../models/chat.dart';
import '../providers/chat_provider.dart';
import '../providers/permissions_provider.dart';
import '../providers/settings_provider.dart';
import 'chat_sidebar.dart' show openChat, startNewChat;
import 'settings_dialog.dart';

/// Counted up by a menu that wants the command palette; AppShell opens it.
final commandPaletteRequestProvider = StateProvider<int>((ref) => 0);

bool get _apple =>
    defaultTargetPlatform == TargetPlatform.macOS || defaultTargetPlatform == TargetPlatform.iOS;

/// The shortcut as people write it on this system.
String get paletteShortcutLabel => _apple ? '⌘K' : 'Ctrl+K';

/// Ctrl+K, or Cmd+K on Apple systems (Ctrl+K deletes to the end of the line
/// there).
bool isPaletteShortcut(KeyEvent event) {
  if (event is! KeyDownEvent || event.logicalKey != LogicalKeyboardKey.keyK) return false;
  final keys = HardwareKeyboard.instance;
  if (keys.isShiftPressed || keys.isAltPressed) return false;
  return _apple
      ? keys.isMetaPressed && !keys.isControlPressed
      : keys.isControlPressed && !keys.isMetaPressed;
}

/// One thing the palette can do.
class PaletteItem {
  final IconData icon;
  final String title;

  /// What sort of thing it is ("Chat", "Settings"), shown at the end of the row
  /// and searched too.
  final String kind;

  /// The design that is in use, the chat that is open.
  final bool isCurrent;

  /// Only shown once something is typed: the list would be too long without.
  final bool onlyInSearch;
  final FutureOr<void> Function() run;

  const PaletteItem({
    required this.icon,
    required this.title,
    required this.kind,
    required this.run,
    this.isCurrent = false,
    this.onlyInSearch = false,
  });
}

/// How many chats are listed before something is typed.
const _recentChats = 8;

/// Everything the palette offers right now. [context] and [ref] belong to the
/// app's shell: they are used after the palette is closed.
List<PaletteItem> paletteItems(
  BuildContext context,
  WidgetRef ref, {
  required ValueChanged<int> openTab,
  required VoidCallback switchModel,
}) {
  final incognito = ref.read(incognitoProvider);
  final deleted = ref.read(chatDeletionProvider);
  final openId = ref.read(activeChatIdProvider).valueOrNull;
  final chats = [
    for (final chat in ref.read(chatListProvider).valueOrNull ?? const <ChatSession>[])
      if (!deleted.contains(chat.id)) chat,
  ];
  final design = ref.read(appearanceProvider).design;
  final mode = ref.read(themeModeProvider);
  final command = L10n.t('palette_kind_command');

  PaletteItem page(IconData icon, String title, int tab) => PaletteItem(
        icon: icon,
        title: title,
        kind: L10n.t('palette_kind_page'),
        run: () => openTab(tab),
      );
  final prefs = ref.read(prefsProvider);

  return [
    PaletteItem(
      icon: Icons.add,
      title: L10n.t('new_chat'),
      kind: command,
      run: () {
        openTab(0);
        return startNewChat(ref);
      },
    ),
    PaletteItem(
      icon: incognito ? Icons.visibility_outlined : Icons.visibility_off_outlined,
      title: L10n.t(incognito ? 'palette_incognito_off' : 'palette_incognito_on'),
      kind: command,
      run: () {
        openTab(0);
        return ref.read(incognitoProvider.notifier).toggle();
      },
    ),
    PaletteItem(
      icon: Icons.swap_horiz,
      title: L10n.t('switch_model'),
      kind: command,
      run: switchModel,
    ),
    for (final (i, chat) in chats.indexed)
      PaletteItem(
        icon: chat.isAgentChat ? Icons.smart_toy_outlined : Icons.chat_bubble_outline,
        title: chat.title,
        kind: L10n.t('palette_kind_chat'),
        isCurrent: chat.id == openId && !incognito,
        onlyInSearch: i >= _recentChats,
        run: () {
          openTab(0);
          return openChat(ref, chat.id);
        },
      ),
    if (mayOpenPage(prefs, 2)) page(Icons.memory_outlined, L10n.t('model_store'), 2),
    if (mayOpenPage(prefs, 3)) page(Icons.calendar_month_outlined, L10n.t('calendar_title'), 3),
    if (mayOpenPage(prefs, 7)) page(Icons.mail_outline, L10n.t('tab_mail'), 7),
    if (mayOpenPage(prefs, 4)) page(Icons.schedule_outlined, L10n.t('routines_title'), 4),
    for (final (tab, name) in SettingsDialog.pages(ref))
      PaletteItem(
        icon: Icons.settings_outlined,
        title: name,
        kind: L10n.t('settings'),
        run: () => showDialog<void>(
          context: context,
          builder: (_) => SettingsDialog(initialTab: tab),
        ),
      ),
    for (final value in MemoDesign.values)
      PaletteItem(
        icon: Icons.palette_outlined,
        title: L10n.t('design_${value.name}'),
        kind: L10n.t('appearance_design'),
        isCurrent: value == design,
        run: () => ref.read(appearanceProvider.notifier).setDesign(value),
      ),
    for (final (value, icon) in const [
      ('light', Icons.light_mode_outlined),
      ('dark', Icons.dark_mode_outlined),
      ('system', Icons.brightness_auto_outlined),
    ])
      PaletteItem(
        icon: icon,
        title: L10n.t('theme_$value'),
        kind: L10n.t('appearance_brightness'),
        isCurrent: value == mode,
        run: () => ref.read(themeModeProvider.notifier).setMode(value),
      ),
  ];
}

/// The items that match [query], best first: the title begins with it, a word of
/// the title does, the title contains it, the kind of thing helps ("settings
/// memory"). The same rank keeps the order of [items].
List<PaletteItem> filterPalette(List<PaletteItem> items, String query) {
  final words = foldLetters(query.trim()).split(RegExp(r'\s+')).where((w) => w.isNotEmpty).toList();
  if (words.isEmpty) return [for (final i in items) if (!i.onlyInSearch) i];
  final whole = words.join(' ');
  int? rank(PaletteItem item) {
    final title = foldLetters(item.title);
    if (title.startsWith(whole)) return 0;
    if (title.contains(' $whole')) return 1;
    if (title.contains(whole)) return 2;
    final all = '$title ${foldLetters(item.kind)}';
    return words.every(all.contains) ? 3 : null;
  }

  final ranked = <(int, int, PaletteItem)>[];
  for (final (n, item) in items.indexed) {
    final r = rank(item);
    if (r != null) ranked.add((r, n, item));
  }
  ranked.sort((a, b) => a.$1 != b.$1 ? a.$1.compareTo(b.$1) : a.$2.compareTo(b.$2));
  return [for (final r in ranked) r.$3];
}

/// Shows the palette and does what was picked, once it is closed.
Future<void> showCommandPalette(BuildContext context, List<PaletteItem> items) async {
  final picked = await showDialog<PaletteItem>(
    context: context,
    builder: (_) => CommandPalette(items: items),
  );
  if (picked == null || !context.mounted) return;
  await picked.run();
}

class _MoveIntent extends Intent {
  const _MoveIntent(this.by);
  final int by;
}

class _PickIntent extends Intent {
  const _PickIntent();
}

class _CloseIntent extends Intent {
  const _CloseIntent();
}

/// One searchable list for the things people look for in menus. Made for the
/// keyboard — type, arrows, Enter, Escape — and just as usable with a finger.
class CommandPalette extends StatefulWidget {
  const CommandPalette({super.key, required this.items});
  final List<PaletteItem> items;

  @override
  State<CommandPalette> createState() => _CommandPaletteState();
}

class _CommandPaletteState extends State<CommandPalette> {
  final _query = TextEditingController();
  final _scroll = ScrollController();
  late List<PaletteItem> _shown = filterPalette(widget.items, '');
  int _selected = 0;
  bool _closed = false;

  double get _rowHeight => 44 * MediaQuery.textScalerOf(context).scale(13) / 13;

  @override
  void dispose() {
    _query.dispose();
    _scroll.dispose();
    super.dispose();
  }

  void _onChanged(String query) {
    setState(() {
      _shown = filterPalette(widget.items, query);
      _selected = 0;
    });
    if (_scroll.hasClients) _scroll.jumpTo(0);
  }

  void _move(int by) {
    if (_shown.isEmpty) return;
    setState(() => _selected = (_selected + by) % _shown.length);
    final top = _selected * _rowHeight;
    if (!_scroll.hasClients) return;
    final position = _scroll.position;
    if (top < position.pixels) {
      _scroll.jumpTo(top);
    } else if (top + _rowHeight > position.pixels + position.viewportDimension) {
      _scroll.jumpTo(math.min(
        top + _rowHeight - position.viewportDimension,
        position.maxScrollExtent,
      ));
    }
  }

  /// Enter can arrive as a key and as the keyboard's "go": it counts once.
  void _close([PaletteItem? item]) {
    if (_closed) return;
    _closed = true;
    Navigator.of(context).pop(item);
  }

  void _pickSelected() {
    if (_shown.isNotEmpty) _close(_shown[_selected]);
  }

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    final screen = MediaQuery.sizeOf(context);
    final wide = screen.width >= 600;
    return Dialog(
      alignment: Alignment.topCenter,
      backgroundColor: c.bgPanel,
      insetPadding: EdgeInsets.fromLTRB(12, wide ? 72 : 24, 12, 12),
      clipBehavior: Clip.antiAlias,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
        side: BorderSide(color: c.borderSoft),
      ),
      child: ConstrainedBox(
        constraints: BoxConstraints(maxWidth: 560, maxHeight: math.min(480, screen.height * 0.7)),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
              child: _field(c),
            ),
            Divider(height: 1, color: c.borderSoft),
            Flexible(child: _shown.isEmpty ? _nothing(c) : _list(c)),
            if (wide && !isMobilePlatform) ...[
              Divider(height: 1, color: c.borderSoft),
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 7),
                child: Align(
                  alignment: AlignmentDirectional.centerStart,
                  child: Text(
                    L10n.t('palette_keys'),
                    style: TextStyle(fontSize: 11, color: c.textDim),
                  ),
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }

  Widget _field(ThemeColors c) => Shortcuts(
        shortcuts: const {
          SingleActivator(LogicalKeyboardKey.arrowDown): _MoveIntent(1),
          SingleActivator(LogicalKeyboardKey.arrowUp): _MoveIntent(-1),
          SingleActivator(LogicalKeyboardKey.enter): _PickIntent(),
          SingleActivator(LogicalKeyboardKey.numpadEnter): _PickIntent(),
          SingleActivator(LogicalKeyboardKey.escape): _CloseIntent(),
          SingleActivator(LogicalKeyboardKey.keyK, control: true): _CloseIntent(),
          SingleActivator(LogicalKeyboardKey.keyK, meta: true): _CloseIntent(),
        },
        child: Actions(
          actions: {
            _MoveIntent: CallbackAction<_MoveIntent>(onInvoke: (i) {
              _move(i.by);
              return null;
            }),
            _PickIntent: CallbackAction<_PickIntent>(onInvoke: (_) {
              _pickSelected();
              return null;
            }),
            _CloseIntent: CallbackAction<_CloseIntent>(onInvoke: (_) {
              _close();
              return null;
            }),
          },
          child: TextField(
            key: const Key('palette_field'),
            controller: _query,
            autofocus: true,
            onChanged: _onChanged,
            onSubmitted: (_) => _pickSelected(),
            textInputAction: TextInputAction.go,
            style: TextStyle(fontSize: 15, color: c.textMain),
            decoration: InputDecoration(
              hintText: L10n.t('palette_hint'),
              hintStyle: TextStyle(fontSize: 15, color: c.textDim),
              hintMaxLines: 1,
              prefixIcon: Icon(Icons.search_rounded, size: 18, color: c.textDim),
              filled: false,
              border: InputBorder.none,
              enabledBorder: InputBorder.none,
              focusedBorder: InputBorder.none,
              contentPadding: const EdgeInsets.symmetric(vertical: 14),
            ),
          ),
        ),
      );

  Widget _nothing(ThemeColors c) => Padding(
        padding: const EdgeInsets.all(24),
        child: Text(
          L10n.t('palette_none'),
          style: TextStyle(fontSize: 13, color: c.textDim),
        ),
      );

  Widget _list(ThemeColors c) => ListView.builder(
        controller: _scroll,
        shrinkWrap: true,
        itemExtent: _rowHeight,
        itemCount: _shown.length,
        itemBuilder: (context, index) {
          final item = _shown[index];
          final selected = index == _selected;
          return MouseRegion(
            // Moving the mouse selects; a list that scrolls under it does not.
            onHover: (_) {
              if (_selected != index) setState(() => _selected = index);
            },
            child: Semantics(
              selected: selected,
              button: true,
              child: GestureDetector(
                behavior: HitTestBehavior.opaque,
                onTap: () => _close(item),
                child: Container(
                  color: selected ? MemoTheme.accentMuted : Colors.transparent,
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  child: Row(
                    children: [
                      Icon(item.icon, size: 16, color: selected ? MemoTheme.accent : c.textDim),
                      const SizedBox(width: 12),
                      Expanded(
                        child: Text(
                          item.title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 13, color: c.textMain),
                        ),
                      ),
                      if (item.isCurrent) ...[
                        const SizedBox(width: 8),
                        Icon(Icons.check, size: 15, color: MemoTheme.accent),
                      ],
                      const SizedBox(width: 12),
                      ConstrainedBox(
                        constraints: const BoxConstraints(maxWidth: 120),
                        child: Text(
                          item.kind,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 11, color: c.textDim),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          );
        },
      );
}
