import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:file_picker/file_picker.dart';
import 'package:path/path.dart' as p;

import '../core/l10n.dart';
import '../core/mention_style.dart';
import '../core/platform_capabilities.dart';
import '../core/theme.dart';
import 'agent/auto_approve.dart';
import 'file_mention_popup.dart';
import 'glass_surface.dart';
import '../models/agent.dart';
import '../models/chat.dart';
import '../models/cli_command.dart';
import '../models/model_capabilities.dart';
import '../models/provider_config.dart';
import '../models/provider_models.dart';
import '../providers/agent_provider.dart';
import '../providers/chat_provider.dart';
import '../providers/models_provider.dart';
import '../providers/orchestra_provider.dart';
import '../providers/provider_provider.dart';
import '../providers/live_realtime_session_provider.dart';
import '../providers/recording_provider.dart';
import '../providers/settings_provider.dart';
import '../providers/skill_provider.dart';
import '../providers/tasklist_provider.dart';
import '../providers/voice_mode_provider.dart';
import '../providers/whatsapp_provider.dart';
import 'orchestra_config_dialog.dart';
import 'orchestra_switch.dart';
import 'slash_menu.dart';
import 'chat_model_selection.dart';
import 'model_picker.dart';
import '../core/friendly_error.dart';

// Intents for the "/" and "@" popups' keyboard navigation. Bound via a
// Shortcuts widget wrapping the composer's TextField — see the Shortcuts/
// Actions nesting in _ChatInputState.build() for why a plain
// Focus.onKeyEvent wrapper (the pre-existing approach for "Enter sends")
// doesn't work for arrow keys: EditableText's own internal handling
// consumes ArrowUp/ArrowDown for cursor movement before an ancestor
// Focus.onKeyEvent would ever see them. Shortcuts+Actions is the same
// mechanism Flutter's own RawAutocomplete uses internally to make exactly
// this case work.
class _PopupArrowDownIntent extends Intent {
  const _PopupArrowDownIntent();
}

class _PopupArrowUpIntent extends Intent {
  const _PopupArrowUpIntent();
}

/// Plain Enter: confirm the popup if one's open, otherwise send the message.
class _PopupEnterIntent extends Intent {
  const _PopupEnterIntent();
}

class _PopupDismissIntent extends Intent {
  const _PopupDismissIntent();
}

/// A CallbackAction whose isEnabled is re-evaluated at invoke time rather
/// than fixed at construction — lets the SAME Shortcuts binding (e.g.
/// ArrowDown) do nothing and fall through to the TextField's default
/// behavior when no popup is open, and drive popup navigation when one is,
/// without swapping the shortcuts/actions maps themselves.
/// Tab that the popup has just used to confirm a choice. Flutter ALSO treats the
/// same key press as "move focus to the next control", so without swallowing it
/// the text box lost the keyboard right after a file was picked.
class _PopupTabIntent extends Intent {
  const _PopupTabIntent();
}

/// Shift+Tab in the composer of an agent: auto-approve on or off.
class _AutoApproveIntent extends Intent {
  const _AutoApproveIntent();
}

class _PopupCallbackAction<T extends Intent> extends CallbackAction<T> {
  final bool Function() isEnabledWhen;
  _PopupCallbackAction({required this.isEnabledWhen, required super.onInvoke});

  @override
  bool isEnabled(T intent, [BuildContext? context]) => isEnabledWhen();
}

class ChatInput extends ConsumerStatefulWidget {
  /// The new-chat screen shows the composer in the middle of the page as a
  /// rounded card with the model picker inside it ([modelPicker]); after the first
  /// message the same composer (same widget state — pass a GlobalKey) sits at the
  /// bottom as always.
  final bool landing;
  final Widget? modelPicker;

  /// Called before a message is sent; returning false cancels the send. The
  /// new-chat screen uses it to ask for the project folder of an Agent chat.
  final Future<bool> Function()? beforeSend;

  const ChatInput({super.key, this.landing = false, this.modelPicker, this.beforeSend});

  @override
  ConsumerState<ChatInput> createState() => _ChatInputState();
}

/// Composer width below which the input bar stacks (text field on its own
/// row, action + send buttons underneath) instead of laying everything out
/// in a single Row — see the LayoutBuilder in [_ChatInputState.build].
/// Deliberately larger than ChatScreen's own sidebar breakpoint: the
/// composer runs out of room while the sidebar is still inline, since it
/// only ever gets the chat pane's width, not the window's.
const double _composerStackBelowWidth = 460;

class _ChatInputState extends ConsumerState<ChatInput> {
  final _controller = MentionTextEditingController();
  final _focusNode = FocusNode();
  final _fieldKey = GlobalKey(); // see the field's KeyedSubtree in build

  // Short phrases that resume a paused Self-Driving task instead of being sent
  // as a chat message (v4.6.0 Faz F). Kept deliberately tight — a longer
  // sentence is treated as a real instruction (recorded as a resume note).
  static final _resumeWordRe = RegExp(
    r'^(devam|devam et|devam edelim|devam ettir|kaldığın yerden devam et|'
    r'devam edebilirsin|sürdür|continue|resume|go on|keep going)[.!]?$',
    caseSensitive: false,
  );
  bool _showTemplates = false;
  String _filterQuery = '';
  int _selectedIndex = 0;
  // Where the "/" being typed starts in the composer (0 = the first character):
  // the menu opens for a "/" anywhere in the message, so a skill can be called
  // from the middle of a sentence ("fix this using /pair-programming").
  int _slashStart = 0;
  // Desktop's FilePicker gives a real filesystem path; the web backend
  // never populates `path` (there's no such concept in a browser) and
  // gives raw `bytes` instead — see file_picker_web.dart's addPickedFile
  // calls, which hard-code path to null on every branch. Both fields are
  // carried side by side (rather than picking one representation) so a
  // path-only check like the old `_pickedImagePath != null` never again
  // silently no-ops on web the way it did before this fix.
  String? _pickedImagePath;
  Uint8List? _pickedImageBytes;
  String? _pickedFileName;

  /// What was in the composer when Incognito was switched off. As long as it is
  /// still that text it is not kept for later (see [_switchDraft]).
  String? _privateText;

  ComposerDraft get _draft => ComposerDraft(
        text: _controller.text,
        filePath: _pickedImagePath,
        fileBytes: _pickedImageBytes,
        fileName: _pickedFileName,
      );

  void _clearPicked() {
    _pickedImagePath = null;
    _pickedImageBytes = null;
    _pickedFileName = null;
  }

  void _showDraft(ComposerDraft draft) {
    setState(() {
      _pickedImagePath = draft.filePath;
      _pickedImageBytes = draft.fileBytes;
      _pickedFileName = draft.fileName;
    });
    _controller.value = TextEditingValue(
      text: draft.text,
      selection: TextSelection.collapsed(offset: draft.text.length),
    );
  }

  /// The one composer serves every chat. What was typed or attached in the chat
  /// that is being left stays with that chat: it used to be deleted (the text) or
  /// to go out with the next message of the other chat (the file).
  void _switchDraft(String from, String to) {
    final drafts = {...ref.read(chatDraftsProvider)};
    final left = _draft;
    final private = ref.read(incognitoProvider) ||
        (_privateText != null && _privateText == left.text);
    final chats = ref.read(chatListProvider).valueOrNull ?? const <ChatSession>[];
    final deleted = chats.isNotEmpty && !chats.any((c) => c.id == from);
    if (left.isEmpty || private || deleted) {
      drafts.remove(from);
    } else {
      drafts[from] = left;
    }
    _privateText = null;
    _showDraft(drafts.remove(to) ?? const ComposerDraft());
    // This runs inside a provider's listener, where no other provider may change.
    Future.microtask(() {
      if (mounted) ref.read(chatDraftsProvider.notifier).state = drafts;
    });
  }

  /// Gives back what could not be sent: to the composer of the chat it was meant
  /// for, in front of what was typed there meanwhile.
  void _restoreDraft(String chatId, ComposerDraft draft) {
    if (!mounted) return;
    if ((ref.read(activeChatIdProvider).valueOrNull ?? '') == chatId) {
      _showDraft(draft.before(_draft));
    } else if (chatId.isNotEmpty) {
      final drafts = ref.read(chatDraftsProvider);
      ref.read(chatDraftsProvider.notifier).state = {
        ...drafts,
        chatId: draft.before(drafts[chatId] ?? const ComposerDraft()),
      };
    }
  }

  static const _imageExtensions = {
    'png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'heic', 'heif',
  };

  /// Whether the staged attachment is a picture (thumbnail preview) or some
  /// other file (icon + name). Decided by the file's extension rather than by
  /// which button picked it: both buttons stage the same way now, and an
  /// image chosen through "attach file" deserves a thumbnail too.
  bool get _pickedIsImage {
    final name = _pickedFileName ??
        (_pickedImagePath != null ? p.basename(_pickedImagePath!) : '');
    final dot = name.lastIndexOf('.');
    if (dot < 0) return false;
    return _imageExtensions.contains(name.substring(dot + 1).toLowerCase());
  }

  /// Lets the user choose a file and STAGES it beside the composer; nothing
  /// is sent here. The send button (or Enter) sends it together with whatever
  /// the user typed, so a prompt can accompany the attachment. "Attach file"
  /// used to hand the pick straight to sendFile(), which sent it at once with
  /// whatever happened to be in the field — and the image button, which
  /// already staged, was the only one that let you write about it.
  Future<void> _pickAttachment(FileType type) async {
    if (ref.read(isSendingProvider)) return;
    // pickFile (singular) replaces pickFiles + allowMultiple: false.
    // PlatformFile.path is null — rather than throwing — whenever the file is
    // not on local disk, which covers web blobs and Android content:// URIs
    // alike, so no kIsWeb special case is needed.
    final file = await FilePicker.pickFile(type: type);
    if (file == null) return;
    final path = file.path;
    // Only read the bytes when there is no path to hand the backend instead:
    // loading a whole file into memory just to discard it would be wasteful
    // on desktop. withData is gone from the API; readAsBytes() replaces it.
    final bytes = path == null ? await file.readAsBytes() : null;
    if (path == null && (bytes == null || bytes.isEmpty)) return;
    if (!mounted) return;
    setState(() {
      _pickedImagePath = path;
      _pickedImageBytes = bytes;
      _pickedFileName = file.name;
    });
    _focusNode.requestFocus();
  }

  Timer? _queueTimer;

  /// Keeps an eye on the messages that wait for this chat's answer to finish.
  void _watchQueue() {
    _queueTimer ??= Timer.periodic(
      const Duration(milliseconds: 400),
      (_) => _sendNextQueued(),
    );
  }

  /// Memo is still answering: the message waits instead of being refused.
  void _queueMessage(String chatId, String text, {required bool hasFile}) {
    final live = ref.read(liveRealtimeSessionProvider).status;
    if (chatId.isEmpty ||
        ref.read(whatsAppChatModeProvider) ||
        live == LiveRealtimeSessionStatus.connecting ||
        live == LiveRealtimeSessionStatus.connected) {
      return;
    }
    if (hasFile) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(L10n.t('queued_no_attachment'))),
      );
      return;
    }
    ref.read(queuedMessagesProvider.notifier).state = [
      ...ref.read(queuedMessagesProvider),
      QueuedMessage(chatId: chatId, text: text, private: ref.read(incognitoProvider)),
    ];
    _controller.clear();
    _dismissPopup();
    _focusNode.requestFocus();
    _watchQueue();
  }

  void _sendNextQueued() {
    final chatId = ref.read(activeChatIdProvider).valueOrNull ?? '';
    final queue = ref.read(queuedMessagesProvider);
    final next = queue.where((q) => q.chatId == chatId).firstOrNull;
    if (next == null) {
      _queueTimer?.cancel();
      _queueTimer = null;
      return;
    }
    final task = ref.read(chatTaskForProvider(chatId));
    if (ref.read(chatBusyProvider) ||
        ref.read(messagesProvider).isLoading ||
        (task != null && (task.running || task.awaitingPlan))) {
      return;
    }
    // After an error, or in another mode than it was written in, the person
    // decides what becomes of it.
    final failed = ref.read(messagesProvider.notifier).lastTurnFailed;
    if (failed ||
        next.private != ref.read(incognitoProvider) ||
        ref.read(whatsAppChatModeProvider)) {
      _takeBackQueued(afterFailure: failed);
      return;
    }
    ref.read(queuedMessagesProvider.notifier).state = [
      for (final q in queue)
        if (!identical(q, next)) q,
    ];
    unawaited(_deliver(chatId, ComposerDraft(text: next.text)));
  }

  /// Puts what waits (or only [one] of it) back into the composer.
  void _takeBackQueued({QueuedMessage? one, bool afterFailure = false}) {
    final chatId = ref.read(activeChatIdProvider).valueOrNull ?? '';
    bool taken(QueuedMessage q) => one == null ? q.chatId == chatId : identical(q, one);
    final queue = ref.read(queuedMessagesProvider);
    final texts = [for (final q in queue) if (taken(q)) q.text];
    if (texts.isEmpty) return;
    ref.read(queuedMessagesProvider.notifier).state = [
      for (final q in queue)
        if (!taken(q)) q,
    ];
    final waited = ComposerDraft(text: texts.join('\n\n'));
    final typed = _draft;
    // What failed is older than what waited behind it, what is being typed newer.
    _showDraft(afterFailure ? typed.before(waited) : waited.before(typed));
  }

  bool _whatsappStopped = false;
  CancelToken? _whatsappCancelToken;

  // "@" file mention — like the "/" menu, this
  // triggers on the current word wherever the cursor is, so "look at
  // @lib/foo.dart please" works mid-sentence too.
  bool _showFileMentions = false;
  String _fileMentionQuery = '';
  List<String> _fileMentionResults = [];
  int _fileMentionSelectedIndex = 0;
  int _fileMentionAtPos = -1;
  int _fileMentionRequestGen = 0;

  // "/" in a CLI chat lists that CLI's own commands (fetched from the
  // backend, which can read .claude/commands & .codex/prompts) instead of
  // Memo's own skill/command menu — a coding agent's configured workflows are
  // what "/" means there, and Memo's skills do not apply to it.
  List<CLICommand> _cliCommands = [];
  int _cliCommandsRequestGen = 0;
  String _cliCommandsLoadedFor = '';

  List<CLICommand> get _filteredCLICommands {
    if (_filterQuery.isEmpty) return _cliCommands;
    final q = _filterQuery.toLowerCase();
    return _cliCommands
        .where((c) =>
            c.name.toLowerCase().contains(q) ||
            c.description.toLowerCase().contains(q))
        .toList();
  }

  /// The rows the "/" menu shows for what has been typed after the slash:
  /// every installed skill and, at the very start of a message, the app's own
  /// commands.
  List<SlashItem> get _filteredItems {
    final chatId = ref.read(activeChatIdProvider).valueOrNull ?? '';
    final skills = ref.read(skillListProvider).valueOrNull ?? const <SkillDefinition>[];
    final active = chatId.isEmpty
        ? const <String>{}
        : ref.read(chatActiveSkillsProvider(chatId)).valueOrNull ?? const <String>{};
    // Sorting and slugging hundreds of skills is not free and this getter runs
    // on every build, arrow key and Enter: rebuild the rows only when their
    // inputs change, and just filter per keystroke.
    final atStart = _slashStart == 0;
    if (!identical(skills, _slashSkills) ||
        !identical(active, _slashActive) ||
        atStart != _slashAtStart ||
        _slashBase == null) {
      _slashSkills = skills;
      _slashActive = active;
      _slashAtStart = atStart;
      _slashBase = buildSlashItems(skills: skills, activeSkills: active, atMessageStart: atStart);
    }
    return filterSlashItems(_slashBase!, _filterQuery);
  }

  List<SkillDefinition>? _slashSkills;
  Set<String>? _slashActive;
  bool _slashAtStart = true;
  List<SlashItem>? _slashBase;

  static final _slashAtEnd = RegExp(r'(^|\s)/([^\s/]*)$');
  static final _wordTail = RegExp(r'^[^\s/]*');

  /// The "/word" the cursor is at the end of, or null. A "/" only counts at the
  /// start of the message or after whitespace, so a path ("src/app") or a URL
  /// never opens the menu.
  ({int start, String query})? _slashTokenAtCursor(String text) {
    final sel = _controller.selection;
    // A selected range is being replaced by the next keystroke, not completed.
    if (sel.isValid && !sel.isCollapsed) return null;
    var cursor = sel.baseOffset;
    if (cursor < 0 || cursor > text.length) cursor = text.length;
    final m = _slashAtEnd.firstMatch(text.substring(0, cursor));
    if (m == null) return null;
    return (start: m.start + m.group(1)!.length, query: m.group(2)!);
  }

  @override
  void initState() {
    super.initState();
    _controller.addListener(_onTextChanged);
    if (ref.read(queuedMessagesProvider).isNotEmpty) _watchQueue();
    HardwareKeyboard.instance.addHandler(_handleHardwareKeyEvent);
  }

  /// Ctrl+Tab: cycle Code Mode's plan/auto/build sub-mode if Code Mode is on
  /// for the active chat — app-wide, deliberately NOT gated on the composer
  /// having focus (a user reasonably expects a mode-switch chord to work regardless
  /// of whether they've clicked into the text field first). Plain Tab:
  /// confirm the file-mention/template popup if one is open — this part
  /// DOES require composer focus, since a popup is always tied to it —
  /// otherwise let normal focus traversal happen (unchanged from before
  /// Code Mode's sub-mode feature existed).
  ///
  /// Registered as a HardwareKeyboard.instance handler rather than a
  /// Shortcuts/Actions binding (which is how every other composer shortcut
  /// in this file works) because HardwareKeyboard handlers run before any
  /// widget-tree key dispatch at all — see HardwareKeyboard.handleKeyEvent's
  /// call order (hardware handlers first, then Focus/Shortcuts bubbling
  /// second). A Shortcuts-based Tab binding here was tried first and did not
  /// fire reliably in the real desktop app despite matching Flutter's
  /// documented Shortcuts/Actions bubbling semantics exactly; this bypasses
  /// that whole class of ordering ambiguity by construction instead of
  /// relying on winning a specific ancestor-chain race.
  ///
  /// Reads ref.read(...) fresh on every call (not a build()-time local like
  /// the rest of this widget) since a hardware handler can fire between
  /// builds — always current, no stale-closure risk.
  bool _handleHardwareKeyEvent(KeyEvent event) {
    if (event is! KeyDownEvent) return false;
    if (event.logicalKey != LogicalKeyboardKey.tab) return false;

    if (HardwareKeyboard.instance.isControlPressed) {
      if (HardwareKeyboard.instance.isShiftPressed) return false; // reserved
      final chatId = ref.read(activeChatIdProvider).valueOrNull ?? '';
      if (chatId.isEmpty) {
        debugPrint('code-submode: Ctrl+Tab pressed but no active chat id');
        return false;
      }
      final codeModeOn = ref.read(chatCodeModeProvider(chatId)).valueOrNull?.enabled ?? false;
      if (!codeModeOn) {
        debugPrint('code-submode: Ctrl+Tab pressed but Code Mode is off for chat $chatId');
        return false;
      }
      debugPrint('code-submode: Ctrl+Tab cycling sub-mode for chat $chatId');
      cycleChatCodeSubMode(ref, chatId);
      return true;
    }

    if (!_focusNode.hasFocus) return false;

    // Shift+Tab (no Ctrl) is the auto-approve switch (_AutoApproveIntent) —
    // never claim it.
    if (HardwareKeyboard.instance.isShiftPressed) return false;

    if (_popupHasRows) {
      _confirmPopupSelection();
      // Returning true from a hardware handler does not stop the focus tree from
      // seeing the same Tab (it would then move focus off the text box), so also
      // flag it for the Shortcuts binding to swallow, and put focus back once the
      // frame is done in case anything moved it anyway.
      _tabConfirmedPopup = true;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        _tabConfirmedPopup = false;
        if (mounted) _focusNode.requestFocus();
      });
      return true;
    }
    return false;
  }

  void _onTextChanged() {
    final text = _controller.text;
    final token = _slashTokenAtCursor(text);
    final isCli = _isCLIChat;
    // A CLI chat lists the CLI's own commands, which only mean something as the
    // first word of the message.
    final show = token != null && (!isCli || token.start == 0);
    final wasShowing = _showTemplates;
    final newQuery = show ? token.query : '';
    final newStart = show ? token.start : 0;
    if (show != _showTemplates || newQuery != _filterQuery || newStart != _slashStart) {
      setState(() {
        _showTemplates = show;
        _filterQuery = newQuery;
        _slashStart = newStart;
        _selectedIndex = 0;
      });
    }
    if (show && !wasShowing && !isCli) {
      // What is installed and what this chat has already called can have
      // changed since the last time the menu was open.
      ref.invalidate(skillListProvider);
      final chatId = ref.read(activeChatIdProvider).valueOrNull ?? '';
      if (chatId.isNotEmpty) ref.invalidate(chatActiveSkillsProvider(chatId));
    }
    if (show) {
      // Refetch each time the popup opens, not once per chat: the backend's
      // list grows the first time the CLI actually runs (it reports its own
      // full command set on its init event), so a list cached from before
      // that would stay permanently short. Typing further characters just
      // filters what's already loaded.
      _ensureCLICommandsLoaded(refresh: !wasShowing);
    } else {
      _checkFileMentionTrigger(text);
    }
  }

  /// Loads the active CLI provider's slash commands. Not a CLI chat ->
  /// clears the list, so the dropdown falls back to Memo's own menu.
  /// The previous list is deliberately left in place while a refresh is in
  /// flight, so reopening "/" never flashes empty.
  Future<void> _ensureCLICommandsLoaded({bool refresh = false}) async {
    final cliType = ref.read(activeChatCLIProviderProvider).valueOrNull ?? '';
    final chatId = ref.read(activeChatIdProvider).valueOrNull ?? '';
    final key = '$cliType|$chatId';
    if (!refresh && key == _cliCommandsLoadedFor) return;

    final gen = ++_cliCommandsRequestGen;
    final switchedChat = key != _cliCommandsLoadedFor;
    _cliCommandsLoadedFor = key;
    if (cliType.isEmpty) {
      if (_cliCommands.isNotEmpty) setState(() => _cliCommands = []);
      return;
    }
    // Another chat's commands are worse than none — drop them immediately
    // rather than showing them until the new list arrives.
    if (switchedChat && _cliCommands.isNotEmpty) {
      setState(() => _cliCommands = []);
    }
    try {
      final cmds = await ref.read(apiClientProvider).listCLICommands(cliType, chatId);
      if (!mounted || gen != _cliCommandsRequestGen) return;
      setState(() => _cliCommands = cmds);
    } catch (_) {
      if (!mounted || gen != _cliCommandsRequestGen) return;
      // A failed lookup must not strand the composer: an empty list renders
      // the popup's normal "no matching command" state, and typing the
      // command by hand still works — the CLI resolves it either way.
      setState(() => _cliCommands = []);
      _cliCommandsLoadedFor = '';
    }
  }

  /// True when "/" should list the CLI's commands rather than Memo's
  /// skills. Driven by the chat's CLI provider, not by whether the fetch
  /// happened to return anything, so a CLI chat with no custom commands
  /// still shows the CLI's (empty) list instead of silently falling back to a
  /// skill menu that would do nothing useful there.
  bool get _isCLIChat =>
      (ref.read(activeChatCLIProviderProvider).valueOrNull ?? '').isNotEmpty;

  /// Looks backward from the cursor to the nearest preceding whitespace (or
  /// start of text) for an "@" starting the current word. If found, fetches
  /// matching project files for the text typed after it.
  void _checkFileMentionTrigger(String text) {
    final cursor = _controller.selection.baseOffset;
    if (cursor < 0 || cursor > text.length) {
      if (_showFileMentions) setState(() => _showFileMentions = false);
      return;
    }
    final upToCursor = text.substring(0, cursor);
    final atIndex = upToCursor.lastIndexOf('@');
    final validStart = atIndex == 0 ||
        (atIndex > 0 && RegExp(r'\s').hasMatch(upToCursor[atIndex - 1]));
    final hasSpaceAfterAt =
        atIndex >= 0 && RegExp(r'\s').hasMatch(upToCursor.substring(atIndex + 1));

    if (atIndex < 0 || !validStart || hasSpaceAfterAt) {
      if (_showFileMentions) setState(() => _showFileMentions = false);
      return;
    }

    final query = upToCursor.substring(atIndex + 1);
    _fileMentionAtPos = atIndex;
    if (query != _fileMentionQuery || !_showFileMentions) {
      _fetchFileMentions(query);
    }
  }

  Future<String> _resolveProjectRoot() async {
    final cliWorkdir = await ref.read(activeChatCLIWorkdirProvider.future);
    if (cliWorkdir.isNotEmpty) return cliWorkdir;
    final chatId = ref.read(activeChatIdProvider).valueOrNull;
    final chats = ref.read(chatListProvider).valueOrNull ?? const [];
    return chats.where((c) => c.id == chatId).firstOrNull?.projectPath ?? '';
  }

  Future<void> _fetchFileMentions(String query) async {
    final gen = ++_fileMentionRequestGen;
    setState(() {
      _showFileMentions = true;
      _fileMentionQuery = query;
      _fileMentionSelectedIndex = 0;
    });
    final root = await _resolveProjectRoot();
    if (!mounted || gen != _fileMentionRequestGen) return;
    if (root.isEmpty) {
      setState(() => _fileMentionResults = []);
      return;
    }
    try {
      final results = await ref.read(apiClientProvider).listProjectFiles(root, query);
      if (!mounted || gen != _fileMentionRequestGen) return;
      setState(() => _fileMentionResults = results);
    } catch (_) {
      if (mounted && gen == _fileMentionRequestGen) {
        setState(() => _fileMentionResults = []);
      }
    }
  }

  void _dismissFileMentions() {
    setState(() => _showFileMentions = false);
  }

  void _selectFileMentionAt(int index) {
    if (index < 0 || index >= _fileMentionResults.length) return;
    final path = _fileMentionResults[index];
    final text = _controller.text;
    final cursor = _controller.selection.baseOffset;
    if (_fileMentionAtPos < 0 || _fileMentionAtPos > text.length || cursor < 0 || cursor > text.length) {
      _dismissFileMentions();
      return;
    }
    final before = text.substring(0, _fileMentionAtPos);
    final after = text.substring(cursor);
    final inserted = '@$path ';
    _controller.text = before + inserted + after;
    _controller.selection = TextSelection.collapsed(offset: before.length + inserted.length);
    setState(() => _showFileMentions = false);
    _focusNode.requestFocus();
  }

  @override
  void dispose() {
    HardwareKeyboard.instance.removeHandler(_handleHardwareKeyEvent);
    _controller.removeListener(_onTextChanged);
    _controller.dispose();
    _focusNode.dispose();
    _whatsappCancelToken?.cancel();
    _queueTimer?.cancel();
    super.dispose();
  }

  void _dismissPopup() {
    setState(() => _showTemplates = false);
  }

  /// Inserts the picked CLI command into the composer without sending, so
  /// arguments can still be typed after it ("/review the auth code").
  void _selectCLICommandAt(int index) {
    final items = _filteredCLICommands;
    if (index < 0 || index >= items.length) return;
    final text = _controller.text;
    final head = (_slashStart + 1 + _filterQuery.length).clamp(0, text.length);
    final tail = text.substring(head + (_wordTail.firstMatch(text.substring(head))?.end ?? 0));
    final inserted = '${items[index].slash} ';
    setState(() => _showTemplates = false);
    _controller.value = TextEditingValue(
      text: text.substring(0, _slashStart) + inserted + tail.trimLeft(),
      selection: TextSelection.collapsed(offset: _slashStart + inserted.length),
    );
    _focusNode.requestFocus();
  }

  void _selectAtIndex(int index) {
    final items = _filteredItems;
    if (index < 0 || index >= items.length) return;
    _pickSlashItem(items[index]);
  }

  /// Applies a picked "/" row. A skill (or a command that takes text) puts its
  /// "/name " in place of the "/word" being typed and leaves the rest of the
  /// message alone, so the person keeps writing; a command that opens a picker
  /// removes the typed "/word" first — it is not part of the message.
  void _pickSlashItem(SlashItem item) {
    final text = _controller.text;
    var end = _controller.selection.baseOffset;
    if (end < 0 || end > text.length) end = text.length;
    final start = _slashStart.clamp(0, end);
    // A cursor in the middle of the word ("/pa|ir"): the rest of that word is
    // part of what is being completed, not text to keep.
    end += _wordTail.firstMatch(text.substring(end))?.end ?? 0;
    final before = text.substring(0, start);
    final after = text.substring(end);
    if (item.kind == SlashKind.action) {
      _controller.value = TextEditingValue(
        text: before + after,
        selection: TextSelection.collapsed(offset: before.length),
      );
      _dismissPopup();
      if (item.key == '/model') {
        _showModelSwitcher();
      } else if (item.key == '/orchestra') {
        _showOrchestraConfig();
      }
      return;
    }
    // One space after the name; none added when the text after already starts
    // with one. The cursor lands after that space, ready for the rest.
    final gap = after.startsWith(RegExp(r'\s')) ? '' : ' ';
    setState(() => _showTemplates = false);
    _controller.value = TextEditingValue(
      text: before + item.key + gap + after,
      selection: TextSelection.collapsed(offset: before.length + item.key.length + 1),
    );
    _focusNode.requestFocus();
  }

  // Popup keyboard navigation (arrows/enter/tab/escape while the "/" or "@"
  // dropdown is open) is NOT handled through Focus.onKeyEvent below — a
  // plain Focus wrapping the TextField only sees keys EditableText's own
  // internal handling didn't already consume, and ArrowUp/ArrowDown are
  // consumed there directly for cursor movement, so an ancestor
  // Focus.onKeyEvent never even fires for them (confirmed: this is why the
  // popups' arrow-key navigation silently did nothing). The one proven
  // mechanism that actually wins against EditableText's own key handling is
  // the same one Flutter's own RawAutocomplete uses internally: a Shortcuts
  // widget mapping the key to an Intent, handled by an Actions widget whose
  // Action.isEnabled gates whether it's actually consumed — see the
  // Shortcuts/Actions wrapping in build() below. isEnabled() returning
  // false (no popup open) correctly lets the key fall through to
  // EditableText's normal behavior instead of swallowing it.
  bool get _popupActive => _showFileMentions || _showTemplates;

  /// A popup with something to pick. Enter, Tab and the arrows belong to the
  /// popup only then: with no rows (nothing matches, the skills are still
  /// loading, "look at /etc") they would otherwise be swallowed and the message
  /// could not be sent until the person dismissed a menu they never asked for.
  bool get _popupHasRows {
    if (_showFileMentions) return _fileMentionResults.isNotEmpty;
    if (_showTemplates) {
      return _isCLIChat ? _filteredCLICommands.isNotEmpty : _filteredItems.isNotEmpty;
    }
    return false;
  }

  /// Set by [_handleHardwareKeyEvent] when a Tab press just confirmed a popup
  /// choice, for the rest of that key event: the Shortcuts binding below then
  /// consumes the same Tab so focus traversal does not run.
  bool _tabConfirmedPopup = false;

  void _movePopupSelection(int delta) {
    if (_showFileMentions) {
      final itemCount = _fileMentionResults.length;
      if (itemCount == 0) return;
      setState(() => _fileMentionSelectedIndex =
          (_fileMentionSelectedIndex + delta + itemCount) % itemCount);
    } else if (_showTemplates) {
      final itemCount = _isCLIChat ? _filteredCLICommands.length : _filteredItems.length;
      if (itemCount == 0) return;
      setState(() => _selectedIndex = (_selectedIndex + delta + itemCount) % itemCount);
    }
  }

  void _confirmPopupSelection() {
    if (_showFileMentions) {
      _selectFileMentionAt(_fileMentionSelectedIndex);
    } else if (_showTemplates) {
      if (_isCLIChat) {
        _selectCLICommandAt(_selectedIndex);
      } else {
        _selectAtIndex(_selectedIndex);
      }
    }
  }

  void _dismissAnyPopup() {
    if (_showFileMentions) {
      _dismissFileMentions();
    } else if (_showTemplates) {
      _dismissPopup();
    }
  }

  Future<void> _send() async {
    final text = _controller.text.trim();
    final imagePath = _pickedImagePath;
    final imageBytes = _pickedImageBytes;
    final hasPickedFile = imagePath != null || imageBytes != null;
    if (text.isEmpty && !hasPickedFile) return;

    // Intercept manual /command entries
    if (!hasPickedFile && text.startsWith('/')) {
      final handled = await _tryHandleManualCommand(text);
      if (handled) return;
    }

    // v4.6.0 Faz F: a Self-Driving task bound to this chat.
    final sendChatId = ref.read(activeChatIdProvider).valueOrNull ?? '';
    final sendChatTask =
        sendChatId.isEmpty ? null : ref.read(chatTaskForProvider(sendChatId));
    if (sendChatTask != null) {
      if (sendChatTask.running || sendChatTask.awaitingPlan) {
        // Composer is disabled in this state; guard the code path too.
        return;
      }
      if (sendChatTask.paused && _resumeWordRe.hasMatch(text)) {
        _controller.clear();
        _dismissPopup();
        await ref
            .read(runningTasksProvider.notifier)
            .resume(sendChatTask.listId);
        return;
      }
      // A paused task otherwise lets the message through as a side question —
      // and also records it so the coder sees it when the task resumes.
      if (sendChatTask.paused && text.isNotEmpty) {
        // Fire-and-forget; a failed note must not block the chat message.
        // ignore: unawaited_futures
        ref.read(apiClientProvider).addTaskNote(sendChatTask.listId, text);
      }
    }

    if (ref.read(chatBusyProvider)) {
      _queueMessage(sendChatId, text, hasFile: hasPickedFile);
      return;
    }

    final before = widget.beforeSend;
    if (before != null && !await before()) return;
    if (!mounted) return;

    // WhatsApp chat mode — route to WhatsApp stream when active
    if (ref.read(whatsAppChatModeProvider)) {
      if (hasPickedFile) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('whatsapp_no_attachment'))),
        );
        return;
      }
      _controller.clear();
      _dismissPopup();
      await _sendWhatsApp(text);
      return;
    }

    // A native Live Mode session (Google Live/OpenAI Realtime) is
    // connected — route typed text into the open session instead of the
    // normal sendMessage() path. Requested by the user: something they'd
    // rather not say out loud (a code snippet, a long piece of text)
    // during a live conversation should still reach the live model.
    final liveStatus = ref.read(liveRealtimeSessionProvider).status;
    if (!hasPickedFile &&
        (liveStatus == LiveRealtimeSessionStatus.connecting || liveStatus == LiveRealtimeSessionStatus.connected)) {
      _controller.clear();
      _dismissPopup();
      _sendToLiveMode(text);
      return;
    }

    // Neither a local model nor an API provider is active — sending would
    // just come back as a raw backend error ("⚠️ Yerel model yüklenmemiş...")
    // that used to surface as a generic, unfriendly snackbar (BUG: the actual
    // backend message got re-wrapped by messages_notifier's catch block into
    // "Mesaj gönderilemedi (...)"). Catch it before it ever leaves the client
    // and show clear next steps instead — the input text is preserved so
    // nothing is lost.
    if (!_hasActiveModel() && !await _localModelAvailable()) {
      if (mounted) _showNoModelGuide();
      return;
    }
    if (!mounted) return;

    final draft = _draft;
    _controller.clear();
    _dismissPopup();
    setState(_clearPicked);
    await _deliver(sendChatId, draft);
    if (mounted) _focusNode.requestFocus();
  }

  /// Sends [draft] to the open chat, [chatId]. What does not get there comes back
  /// into the composer.
  Future<void> _deliver(String chatId, ComposerDraft draft) async {
    final text = draft.text.trim();
    var sent = false;
    try {
      if (draft.filePath != null || draft.fileBytes != null) {
        sent = await ref.read(messagesProvider.notifier).sendFile(
              text,
              filePath: draft.filePath,
              fileBytes: draft.fileBytes,
              fileName: draft.fileName,
            );
      } else {
        sent = await ref.read(messagesProvider.notifier).sendMessage(text);
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text('${L10n.t('error')}: ${FriendlyError.describeGeneric(e)}')));
      }
    }

    if (mounted && !sent) _restoreDraft(chatId, draft);
  }

  /// Routes typed [text] into an open native Live Mode session
  /// (liveRealtimeSessionProvider.injectText) instead of the normal
  /// sendMessage() path — see _send()'s branch above. A typed aside is shown
  /// and saved exactly like something the user said out loud (recordLine).
  void _sendToLiveMode(String text) {
    ref.read(liveRealtimeSessionProvider.notifier)
      ..recordLine('user', text)
      ..injectText(text);
  }

  Future<void> _sendWhatsApp(String text) async {
    final api = ref.read(apiClientProvider);
    final timestamp = DateTime.now().toIso8601String().substring(11, 19);
    final userMsg = ChatMessage(
      role: 'user',
      content: text,
      timestamp: timestamp,
    );

    _whatsappStopped = false;
    _whatsappCancelToken?.cancel();
    _whatsappCancelToken = CancelToken();

    if (!mounted) return;
    ref.read(isSendingProvider.notifier).state = true;
    ref.read(messagesProvider.notifier).addMessage(userMsg);

    ref.read(streamingContentProvider.notifier).state = '';
    ref.read(streamingAgentEventsProvider.notifier).state = [];

    List<AgentEvent> finalAgentEvents = [];
    String accumulatedContent = '';
    try {
      await for (final chunk in api
          .sendWhatsAppChatStream(
            text,
            cancelToken: _whatsappCancelToken,
          )
          .timeout(
            const Duration(seconds: 300),
            onTimeout: (sink) => sink.addError(Exception(
              L10n.t('whatsapp_timeout'),
            )),
          )) {
        if (chunk.finishReason == 'agent_event') {
          try {
            final decoded = json.decode(chunk.content);
            if (decoded is! Map<String, dynamic>) continue;
            final ev = AgentEvent.fromJson(decoded);
            final events = [...ref.read(streamingAgentEventsProvider)];
            if (ev.type == 'tool_executing' ||
                ev.type == 'tool_result' ||
                ev.type == 'tool_error') {
              if (events.isNotEmpty && events.last.type == 'tool_executing') {
                events[events.length - 1] = ev;
              } else {
                events.add(ev);
              }
              ref.read(streamingAgentEventsProvider.notifier).state = events;
              finalAgentEvents = events;
            }
          } catch (_) {
            // ignore malformed event payloads
          }
        } else {
          accumulatedContent += chunk.content;
          ref.read(streamingContentProvider.notifier).state = accumulatedContent;
        }
      }

      if (_whatsappStopped) {
        _whatsappStopped = false;
        ref.read(streamingContentProvider.notifier).state = '';
        ref.read(streamingAgentEventsProvider.notifier).state = [];
        return;
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('whatsapp_error', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
    } finally {
      final stopped = _whatsappStopped;
      _whatsappStopped = false;
      _whatsappCancelToken?.cancel();
      _whatsappCancelToken = null;

      if (!stopped) {
        final full = ref.read(streamingContentProvider);
        if (full.isNotEmpty || finalAgentEvents.isNotEmpty) {
          ref.read(messagesProvider.notifier).addMessage(
                ChatMessage(
                  role: 'assistant',
                  content: full,
                  timestamp: timestamp,
                  agentEvents:
                      finalAgentEvents.isNotEmpty ? finalAgentEvents : null,
                ),
              );
        }
      }
      ref.read(streamingContentProvider.notifier).state = '';
      ref.read(streamingAgentEventsProvider.notifier).state = [];
      ref.read(isSendingProvider.notifier).state = false;
      ref.read(messagesProvider.notifier).refresh();
    }
  }

  /// Check if text matches a command key; if so, execute it instead of sending.
  Future<bool> _tryHandleManualCommand(String text) async {
    final cmd = text.split(' ').first;

    // Action commands
    if (cmd == '/model') {
      _showModelSwitcher();
      return true;
    }
    if (cmd == '/orchestra') {
      _showOrchestraConfig();
      return true;
    }
    return false; // Not a known command, send as-is
  }

  /// Whether a chat request would actually have somewhere to go: either an
  /// API provider is active, or a local model runs or is started by the message
  /// (the backend holds the message until it is ready). Read from
  /// already-cached provider state (EngineStrip keeps both providers alive
  /// at the app-shell level) — no network round trip.
  bool _hasActiveModel() {
    final activeProviderType = ref.read(activeProviderTypeProvider).valueOrNull ?? '';
    if (activeProviderType.isNotEmpty) return true;
    if ((ref.read(activeChatCLIProviderProvider).valueOrNull ?? '').isNotEmpty) return true;
    return ref.read(modelStatusProvider).valueOrNull?.canAnswer ?? false;
  }

  /// The cached status can be half a minute old, so a model that was downloaded
  /// just now is asked for once before the person is told there is none.
  Future<bool> _localModelAvailable() async {
    try {
      final status = await ref.read(apiClientProvider).getModelStatus();
      if (status.canAnswer && mounted) ref.invalidate(modelStatusProvider);
      return status.canAnswer;
    } catch (_) {
      return false;
    }
  }

  void _showNoModelGuide() {
    showDialog(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('no_model_guide_title')),
        content: Text(L10n.t('no_model_guide_body')),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(),
            child: Text(L10n.t('cancel')),
          ),
          FilledButton(
            onPressed: () {
              Navigator.of(ctx).pop();
              _showModelSwitcher();
            },
            child: Text(L10n.t('choose_model_action')),
          ),
        ],
      ),
    );
  }

  Future<void> _showModelSwitcher() async {
    final api = ref.read(apiClientProvider);
    String activeProvider;
    List<ProviderConfig> providers;

    try {
      activeProvider = await api.getActiveProvider();
      providers = await api.getProviders();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(
              L10n.t('providers_load_failed', {
                'e': FriendlyError.describeGeneric(e),
              }),
            ),
          ),
        );
      }
      return;
    }

    if (!mounted) return;

    final chatId = ref.read(activeChatIdProvider).valueOrNull;
    final mutedColor = MemoTheme.of(context).textMuted;
    Future<List<ModelPickerEntry>> entries({bool fresh = false}) async {
      final results = await Future.wait<Object>([
        api
            .listProviderModels(kSubscriptionsProviderName, fresh: fresh)
            .then<List<ProviderModel>>((list) => list.models)
            .catchError((Object e) {
              debugPrint('chat_input: subscription model list unavailable: $e');
              return const <ProviderModel>[];
            }),
        chatId == null
            ? Future<String>.value('')
            : api.getChatCLIProvider(chatId),
      ]);
      return chatModelPickerEntries(
        providers: providers,
        subscriptionModels: results[0] as List<ProviderModel>,
        activeProvider: activeProvider,
        cliType: results[1] as String,
        mutedColor: mutedColor,
      );
    }

    final List<ModelPickerEntry> initial;
    try {
      initial = await entries();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(
              L10n.t('providers_load_failed', {
                'e': FriendlyError.describeGeneric(e),
              }),
            ),
          ),
        );
      }
      return;
    }
    if (!mounted) return;
    _focusNode.unfocus();
    final box = context.findRenderObject() as RenderBox;
    final selected = await showModelPicker(
      context: context,
      anchor: box.localToGlobal(Offset.zero) & box.size,
      entries: initial,
      refresh: () async => mounted ? await entries(fresh: true) : null,
      firstRefreshAfter: const Duration(milliseconds: 2500),
      footer: ModelPickerEntry.item(
        value: '__openrouter_oauth__',
        title: L10n.t('login_openrouter'),
        leading: Icon(
          Icons.key_outlined,
          size: 16,
          color: MemoTheme.warningOrange,
        ),
      ),
    );

    if (selected == null || !mounted) return;

    if (selected == '__openrouter_oauth__') {
      await _startOpenRouterOAuth();
      return;
    }

    try {
      final selectedProvider = providers
          .where((p) => p.name == selected)
          .firstOrNull;
      if (selectedProvider != null &&
          ProviderDefaults.isCLIType(selectedProvider.type)) {
        if (chatId == null) return;
        await api.setChatCLIProvider(chatId, selectedProvider.type);
        if (!mounted) return;
        await setupCLIChat(context, ref, chatId);
        ref.invalidate(activeChatCLIProviderProvider);
      } else {
        final provider = await selectNonCLIChatModel(
          api,
          selected,
          chatId: chatId,
        );
        ref.read(activeProviderTypeProvider.notifier).setActive(provider);
        ref.invalidate(activeChatCLIProviderProvider);
        ref.invalidate(providerListProvider);
      }
      if (selected == 'local') ref.invalidate(modelStatusProvider);
      final name = initial
          .firstWhere((entry) => entry.value == selected)
          .title;
      final forCLI = selectedProvider != null &&
          ProviderDefaults.isCLIType(selectedProvider.type);
      if (!forCLI && mounted && await orchestraStaysOn(context, ref, name)) return;
      final switched = selected == 'local'
          ? await localModelSwitchMessage(api)
          : L10n.t('switched_to', {'name': name});
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(switched),
            duration: const Duration(seconds: 2),
          ),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(
              L10n.t('switch_failed', {'e': FriendlyError.describeGeneric(e)}),
            ),
          ),
        );
      }
    }
  }

  Future<void> _startOpenRouterOAuth() async {
    final api = ref.read(apiClientProvider);

    if (!mounted) return;

    // Step 1: Enter API key
    final keyController = TextEditingController();
    final keyResult = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(L10n.t('openrouter_connect')),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(
              L10n.t('openrouter_key_instructions'),
              style: const TextStyle(fontSize: 13),
            ),
            const SizedBox(height: 4),
            Text(
              L10n.t('openrouter_key_hint'),
              style: const TextStyle(fontSize: 12, color: Colors.grey),
            ),
            const SizedBox(height: 16),
            TextField(
              controller: keyController,
              decoration: InputDecoration(
                labelText: L10n.t('api_key'),
                hintText: 'sk-or-...',
                border: const OutlineInputBorder(),
              ),
              obscureText: true,
              autofocus: true,
            ),
          ],
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(),
            child: Text(L10n.t('cancel')),
          ),
          FilledButton(
            onPressed: () {
              final key = keyController.text.trim();
              if (key.isEmpty) return;
              Navigator.of(ctx).pop(key);
            },
            child: Text(L10n.t('continue_btn')),
          ),
        ],
      ),
    );

    keyController.dispose();
    if (keyResult == null || keyResult.isEmpty || !mounted) return;

    // Step 2: Fetch models from OpenRouter
    // Show loading
    showDialog(
      context: context,
      barrierDismissible: false,
      builder: (_) => Center(
        child: Card(
          child: Padding(
            padding: const EdgeInsets.all(24),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                const CircularProgressIndicator(),
                const SizedBox(height: 16),
                Text(L10n.t('models_loading')),
              ],
            ),
          ),
        ),
      ),
    );

    List<Map<String, dynamic>> models;
    try {
      final result = await api.fetchOpenRouterModels(keyResult);
      if (mounted) Navigator.of(context).pop(); // close loading
      if (result['status'] != 'ok') {
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
              content: Text('❌ ${result['error'] ?? L10n.t('models_fetch_error_short')}'),
            ),
          );
        }
        return;
      }
      final rawModels = result['models'];
      models = (rawModels is List) ? rawModels.cast<Map<String, dynamic>>() : <Map<String, dynamic>>[];
    } catch (e) {
      if (mounted) {
        Navigator.of(context).pop();
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('error_with_detail', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
      return;
    }

    if (!mounted) return;

    // Step 3: Show model browser
    final selectedModel = await showDialog<String>(
      context: context,
      builder: (ctx) => _OpenRouterModelDialog(models: models),
    );

    if (selectedModel == null || !mounted) return;

    // Step 4: Save provider with selected model
    try {
      final result = await api.connectOpenRouter(
        apiKey: keyResult,
        model: selectedModel,
      );
      if (result['status'] == 'done' && mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(L10n.t('openrouter_connected')),
            backgroundColor: MemoTheme.green,
          ),
        );
        ref.invalidate(providerListProvider);
        ref.invalidate(activeProviderTypeProvider);
      } else if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('❌ ${result['error'] ?? L10n.t('connection_error')}'),
            backgroundColor: MemoTheme.red,
          ),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(content: Text(L10n.t('error_with_detail', {'e': FriendlyError.describeGeneric(e)}))),
        );
      }
    }
  }

  Future<void> _showOrchestraConfig() async {
    await showDialog(
      context: context,
      builder: (_) => const OrchestraConfigDialog(),
    );
  }

  @override
  Widget build(BuildContext context) {
    final isSending = ref.watch(isSendingProvider);
    final orchestraAsync = ref.watch(orchestraConfigProvider);
    final orchestraEnabled = orchestraAsync.valueOrNull?.enabled ?? false;
    // The bar is a card of its own: in designs with floating panels, and in the
    // page design, where it closes the reading column.
    final floatingBar = MemoTheme.of(context).floating ||
        MemoTheme.design.messages == MessageLayout.page;

    // v4.6.0 Faz F: a Self-Driving task running in the active chat owns the
    // composer. The user stops it (red button -> pause) to ask a question,
    // then types "devam" to continue. A paused task leaves the input open.
    final sdChatId = ref.watch(activeChatIdProvider).valueOrNull ?? '';
    final sdTask = sdChatId.isEmpty
        ? null
        : ref.watch(chatTaskForProvider(sdChatId));
    final taskLocksInput =
        sdTask != null && (sdTask.running || sdTask.awaitingPlan);
    // The chat may also be answering without us reading along (it was opened
    // again in the middle of an answer): it can be stopped just the same.
    final isBusy =
        isSending || (ref.watch(chatWorkingProvider) && !taskLocksInput);

    final whatsAppMode = ref.watch(whatsAppChatModeProvider);
    final queued = [
      for (final q in ref.watch(queuedMessagesProvider))
        if (q.chatId == sdChatId) q,
    ];

    ref.listen(activeChatIdProvider, (prev, next) {
      final prevId = prev?.valueOrNull ?? '';
      final nextId = next.valueOrNull ?? '';
      // No id yet, or none for a moment: what is typed stays where it is.
      if (prevId != nextId && prevId.isNotEmpty && nextId.isNotEmpty) {
        _switchDraft(prevId, nextId);
        _watchQueue();
      }
    });
    ref.listen(incognitoProvider, (prev, next) {
      if (prev == true && !next && !_draft.isEmpty) _privateText = _controller.text;
      if (prev == null || prev == next) return;
      // What waits was written for the mode that is being left. This runs inside a
      // provider's listener, where no other provider may change.
      Future.microtask(() {
        if (!mounted) return;
        _takeBackQueued();
        if (prev && !next && !_draft.isEmpty) _privateText = _controller.text;
      });
    });

    // A question that was to be asked again and could not be sent.
    ref.listen(composerReturnProvider, (_, next) {
      if (next == null) return;
      final (chatId, draft) = next;
      // This runs inside a provider's listener, where no other provider may change.
      Future.microtask(() {
        _restoreDraft(chatId, draft);
        if (mounted) ref.read(composerReturnProvider.notifier).state = null;
      });
    });

    // Starter text pushed from the welcome screen — fill the field and focus.
    ref.listen(composerDraftProvider, (_, next) {
      if (next != null && next.isNotEmpty) {
        _controller.text = next;
        _controller.selection = TextSelection.fromPosition(
          TextPosition(offset: next.length),
        );
        _focusNode.requestFocus();
        ref.read(composerDraftProvider.notifier).state = null;
      }
    });
    ref.listen(composerFocusRequestProvider, (_, _) {
      // A phone would open its keyboard over the page.
      if (!isMobilePlatform) _focusNode.requestFocus();
    });

    if (_showTemplates && !_isCLIChat) {
      ref.watch(skillListProvider);
      final slashChatId = ref.watch(activeChatIdProvider).valueOrNull ?? '';
      if (slashChatId.isNotEmpty) ref.watch(chatActiveSkillsProvider(slashChatId));
    }

    final popup = _showFileMentions
        ? Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16),
            child: FileMentionPopup(
              results: _fileMentionResults,
              selectedIndex: _fileMentionSelectedIndex,
              onSelect: _selectFileMentionAt,
            ),
          )
        : _showTemplates
            ? Padding(
                padding: const EdgeInsets.symmetric(horizontal: 16),
                child: _isCLIChat
                    ? _CLICommandPopup(
                        commands: _filteredCLICommands,
                        selectedIndex: _selectedIndex,
                        onSelect: _selectCLICommandAt,
                      )
                    : SlashMenuPopup(
                        items: _filteredItems,
                        selectedIndex: _selectedIndex,
                        loading: ref.watch(skillListProvider).isLoading,
                        loadFailed: ref.watch(skillListProvider).hasError &&
                            !ref.watch(skillListProvider).hasValue,
                        onSelect: _pickSlashItem,
                      ),
              )
            : null;

    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        // A plain Column child, not the previous SizedBox(height:0) +
        // OverflowBox + Stack "float without affecting layout" trick — that
        // construct made the popup untouchable by ANY pointer input (arrow
        // keys, mouse wheel scroll, even taps), reported live: neither
        // keyboard navigation nor scrolling worked at all. Zero-height
        // overflow-painted content sits outside the normal hit-test
        // geometry Flutter expects, so nothing reached it. This trades a
        // few pixels of the message list shifting up while a popup is open
        // for interaction that is guaranteed to actually work.
        // Always one child in this slot (an empty box when no popup is open).
        // The popup used to be inserted as the FIRST child only while open,
        // which shifted every unkeyed sibling after it: the input bar below was
        // rebuilt from scratch, its text field lost the keyboard focus, and the
        // person had to click it again after typing "@".
        popup ?? const SizedBox.shrink(),
        for (final waiting in queued)
          _QueuedMessageRow(
            text: waiting.text,
            onCancel: () => _takeBackQueued(one: waiting),
          ),
        // Image preview
        if (_pickedImagePath != null || _pickedImageBytes != null)
          Container(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
            decoration: BoxDecoration(
              color: MemoTheme.of(context).bgApp,
              border: Border(
                top: BorderSide(color: MemoTheme.of(context).borderSoft),
              ),
            ),
            child: Row(
              children: [
                ClipRRect(
                  borderRadius: BorderRadius.circular(8),
                  child: !_pickedIsImage
                      // Not a picture: Image.file/memory would throw while
                      // decoding it, so show a file tile instead.
                      ? Container(
                          width: 60,
                          height: 60,
                          color: MemoTheme.of(context).bgElement,
                          child: Icon(
                            Icons.insert_drive_file_outlined,
                            size: 28,
                            color: MemoTheme.of(context).textDim,
                          ),
                        )
                      : _pickedImagePath != null
                          ? Image.file(
                              File(_pickedImagePath!),
                              width: 60,
                              height: 60,
                              fit: BoxFit.cover,
                              errorBuilder: (_, _, _) => const SizedBox(width: 60, height: 60),
                            )
                          : Image.memory(
                              _pickedImageBytes!,
                              width: 60,
                              height: 60,
                              fit: BoxFit.cover,
                              errorBuilder: (_, _, _) => const SizedBox(width: 60, height: 60),
                            ),
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: Text(
                    _pickedFileName ??
                        (_pickedImagePath != null
                            ? p.basename(_pickedImagePath!)
                            : ''),
                    style: TextStyle(
                      fontSize: 12,
                      color: MemoTheme.of(context).textDim,
                    ),
                    overflow: TextOverflow.ellipsis,
                  ),
                ),
                IconButton(
                  icon: Icon(Icons.close, size: 16),
                  padding: EdgeInsets.zero,
                  constraints: BoxConstraints(),
                  color: MemoTheme.of(context).textDim,
                  onPressed: () => setState(_clearPicked),
                ),
              ],
            ),
          ),
        // Input area — a floating card in floating designs and in the page
        // design's reading column; a flush, top-bordered bar in the others.
        Center(
          // Keyed so that no sibling appearing or disappearing above it (a
          // popup, an attachment preview) can make Flutter re-create the input
          // bar and drop the text field's focus.
          key: const ValueKey('chat-input-area'),
          heightFactor: 1,
          child: ConstrainedBox(
          constraints: BoxConstraints(
            maxWidth: widget.landing
                ? double.infinity
                : MemoTheme.design.columnMaxWidth ?? double.infinity,
          ),
          child: Padding(
          padding: !widget.landing && floatingBar
              ? const EdgeInsets.fromLTRB(12, 8, 12, 12)
              : EdgeInsets.zero,
          child: GlassBlur(
          borderRadius: widget.landing || floatingBar
              ? BorderRadius.circular(MemoTheme.radiusLg)
              : BorderRadius.zero,
          child: Container(
          padding: widget.landing
              ? const EdgeInsets.fromLTRB(18, 14, 14, 12)
              : EdgeInsets.symmetric(
                  horizontal: 16,
                  vertical: MemoTheme.design.shadows ? 12 : 8,
                ),
          decoration: widget.landing || floatingBar
              ? BoxDecoration(
                  color: MemoTheme.of(context).bgPanel,
                  borderRadius: BorderRadius.circular(MemoTheme.radiusLg),
                  border: Border.all(color: MemoTheme.of(context).borderSoft),
                  boxShadow: MemoTheme.shadowLg,
                )
              : BoxDecoration(
                  color: MemoTheme.of(context).bgApp,
                  border: Border(
                    top: BorderSide(color: MemoTheme.of(context).borderSoft),
                  ),
                ),
          child: LayoutBuilder(
            builder: (context, constraints) {
            // The fixed-width children of this bar (4-6 icon buttons, their
            // gaps, and the 42px send button) take ~225px regardless of how
            // much width is available, so under a narrow viewport the
            // Expanded text field below is left with almost nothing and its
            // hint wraps one character per line — reported live as "there's
            // no text box" at phone width. Below the breakpoint, stack
            // instead: the field gets its own full-width row, with the
            // action buttons and send button on a second row underneath.
            final narrow = constraints.maxWidth < _composerStackBelowWidth;
            // Recording and the voice loop need files on this device: in the
            // browser version both buttons could only fail.
            final voiceInput = !kIsWeb &&
                ((ref.watch(whisperEnabledProvider).valueOrNull ?? false) ||
                    (ref.watch(speechProviderEnabledProvider).valueOrNull ??
                        false));
            final recState = ref.watch(recordingProvider);
            // A Claude Code / Codex chat never goes through Orchestra.
            final orchestraHere = orchestraEnabled &&
                (ref.watch(activeChatCLIProviderProvider).valueOrNull ?? '').isEmpty;
            final caps = resolveModelInputCapabilities(
              activeProvider:
                  ref.watch(activeProviderTypeProvider).valueOrNull ?? '',
              cliType:
                  ref.watch(activeChatCLIProviderProvider).valueOrNull ?? '',
              providers:
                  ref.watch(providerListProvider).valueOrNull ?? const [],
              localStatus: ref.watch(modelStatusOnceProvider).valueOrNull,
              localModels:
                  ref.watch(localModelsProvider).valueOrNull ?? const [],
              orchestraEnabled: orchestraHere,
            );
            final actions = <Widget>[
              if (caps.supportsImages || orchestraHere) ...[
                _InputIconButton(
                  icon: Icons.image_outlined,
                  tooltip: L10n.t(orchestraHere ? 'orchestra_not_available' : 'attach_image'),
                  disabled: orchestraHere,
                  onTap: () => _pickAttachment(FileType.image),
                ),
                const SizedBox(width: 4),
              ],
              if (caps.supportsFiles || orchestraHere) ...[
                _InputIconButton(
                  icon: Icons.attach_file,
                  tooltip: L10n.t(orchestraHere ? 'orchestra_not_available' : 'attach_file'),
                  disabled: orchestraHere,
                  onTap: () => _pickAttachment(FileType.any),
                ),
                const SizedBox(width: 4),
              ],
              // Orchestra quick toggle
              _InputIconButton(
                icon: orchestraEnabled ? Icons.queue_music : Icons.queue_music_outlined,
                tooltip: orchestraEnabled
                    ? L10n.t('orchestra_toggle_on')
                    : L10n.t('orchestra_toggle_off'),
                disabled: false,
                iconColor: orchestraEnabled ? MemoTheme.accent : null,
                onTap: () => switchOrchestra(context, ref, on: !orchestraEnabled),
                onLongPress: _showOrchestraConfig,
              ),
              // Mic toggle for voice keyboard — shown only when something can
              // turn speech into text: Whisper on this computer or a provider
              // (or a capture/transcription is actively in flight).
              if (voiceInput || recState != RecordingState.idle) ...[
                const SizedBox(width: 4),
                () {
                final isRecording = recState == RecordingState.recording;
                final isTranscribing = recState == RecordingState.transcribing;

                return TweenAnimationBuilder<double>(
                  tween: Tween(begin: 1.0, end: isRecording ? 1.12 : 1.0),
                  duration: const Duration(milliseconds: 800),
                  curve: Curves.easeInOut,
                  builder: (context, scale, _) {
                    return AnimatedContainer(
                      duration: const Duration(milliseconds: 300),
                      decoration: BoxDecoration(
                        shape: BoxShape.circle,
                        boxShadow: isRecording
                            ? [
                                BoxShadow(
                                  color: MemoTheme.red.withAlpha(80),
                                  blurRadius: 16,
                                  spreadRadius: 3,
                                ),
                              ]
                            : [],
                      ),
                      child: Transform.scale(
                        scale: scale,
                        child: _InputIconButton(
                          icon: isRecording
                              ? Icons.mic
                              : isTranscribing
                                  ? Icons.hourglass_top
                                  : Icons.mic_outlined,
                          tooltip: isRecording
                              ? L10n.t('mic_stop_recording')
                              : isTranscribing
                                  ? L10n.t('mic_transcribing')
                                  : L10n.t('mic_start_recording'),
                          disabled: isSending || isTranscribing,
                          iconColor: isRecording
                              ? MemoTheme.red
                              : isTranscribing
                                  ? MemoTheme.accent
                                  : null,
                          onTap: () async {
                            final notifier = ref.read(recordingProvider.notifier);
                            if (isRecording) {
                              final text = await notifier.stop();
                              if (text != null && text.isNotEmpty && mounted) {
                                final current = _controller.text;
                                final sep = current.isEmpty ? '' : ' ';
                                _controller.text = '$current$sep$text';
                                _controller.selection = TextSelection.collapsed(
                                  offset: _controller.text.length,
                                );
                                _focusNode.requestFocus();
                              }
                            } else {
                              notifier.start();
                            }
                          },
                        ),
                      ),
                    );
                  },
                );
              }(),
              ],
              // Voice mode toggle: continuous listen → send → speak-reply,
              // cross-modal with typing (either way still works while this
              // is on). Separate from the mic button above, which is a
              // single push-to-talk-into-the-text-field capture. Gated by
              // Live Mode's own Enabled toggle (see docs/plans/
              // PLAN_live_mode_v2.md) — graduated out of Beta, so this no
              // longer depends on betaFeaturesProvider.
              if (!kIsWeb &&
                  (ref.watch(liveModeConfigProvider).valueOrNull?.enabled ??
                      false)) ...[
                const SizedBox(width: 4),
                // Which engine is active decides which voice loop the
                // toggle button drives: google_live/openai_realtime are
                // full-duplex native sessions (liveRealtimeSessionProvider,
                // real mic streaming + playback — see
                // live_realtime_session_provider.dart); everything else
                // (local/elevenlabs/custom) stays on the discrete
                // VAD -> transcribe -> chat -> synthesize loop
                // (voiceModeProvider) unchanged. Found via real-world
                // testing that this branch was missing entirely — the
                // button always used voiceModeProvider regardless of the
                // selected engine, so native engines silently fell back to
                // local whisper.cpp transcription instead of ever opening
                // their own session.
                // liveRealtimePlaybackSupported gates this too: the native
                // engines' streaming PCM playback (core/live_pcm_player.dart)
                // is Linux-only — it already threw UnsupportedError on macOS
                // and Windows before mobile was a target. Falling through to
                // the discrete loop is a deliberate fallback here, not the
                // silent one described above: that one happened regardless of
                // platform and lost a working native session, while this one
                // only fires where the native session cannot produce sound at
                // all, and the discrete loop's playback (WavPlayer) does work.
                // The person is told once, see _sayOtherVoiceEngine.
                if (liveRealtimePlaybackSupported &&
                    nativeVoiceEngines
                        .contains(ref.watch(liveModeConfigProvider).valueOrNull?.activeEngine))
                  ..._buildRealtimeVoiceControls(ref)
                else
                  ..._buildDiscreteVoiceControls(ref),
              ],
              // Status label when recording/transcribing
              if (ref.watch(recordingProvider) != RecordingState.idle)
                Padding(
                  padding: const EdgeInsets.only(left: 8),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      if (ref.watch(recordingProvider) == RecordingState.transcribing)
                        SizedBox(
                          width: 14,
                          height: 14,
                          child: CircularProgressIndicator(
                            strokeWidth: 2,
                            color: MemoTheme.accent,
                          ),
                        ),
                      if (ref.watch(recordingProvider) == RecordingState.transcribing)
                        const SizedBox(width: 6),
                      if (ref.watch(recordingProvider) == RecordingState.recording)
                        _RecordingDot(),
                      if (ref.watch(recordingProvider) == RecordingState.recording)
                        const SizedBox(width: 6),
                      Text(
                        ref.watch(recordingProvider) == RecordingState.recording
                            ? L10n.t('mic_recording')
                            : L10n.t('mic_transcribing'),
                        style: TextStyle(
                          fontSize: 12,
                          color: ref.watch(recordingProvider) == RecordingState.recording
                              ? MemoTheme.red
                              : MemoTheme.accent,
                        ),
                      ),
                    ],
                  ),
                ),
            ];

            // ─── Text Input ──────────────────────────
            // Keyed so the text field keeps its state (draft, focus, keyboard
            // connection) when the layout around it changes shape: new-chat screen
            // <-> bottom bar, and a window resized across the narrow breakpoint
            // (Column <-> Row put it at a different place in the tree).
            // Its own frame only where the bar around it is not a card already:
            // two frames inside each other read as two text boxes.
            final framed = !widget.landing &&
                !floatingBar &&
                MemoTheme.design.messages != MessageLayout.console;
            final field = KeyedSubtree(key: _fieldKey, child: Container(
                  constraints: const BoxConstraints(maxHeight: 160),
                  decoration: framed
                      ? BoxDecoration(
                          color: MemoTheme.of(context).bgPanel,
                          borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
                          border: Border.all(color: MemoTheme.of(context).borderSoft),
                        )
                      : null,
                  child: Shortcuts(
                    shortcuts: const {
                      SingleActivator(LogicalKeyboardKey.arrowDown): _PopupArrowDownIntent(),
                      SingleActivator(LogicalKeyboardKey.arrowUp): _PopupArrowUpIntent(),
                      // Plain Enter only — SingleActivator defaults every
                      // modifier to false, so Shift+Enter (insert newline)
                      // isn't matched here and falls through to
                      // EditableText's own default behavior untouched.
                      SingleActivator(LogicalKeyboardKey.enter): _PopupEnterIntent(),
                      // Tab is deliberately NOT bound here — see
                      // _handleHardwareKeyEvent's doc comment for why the
                      // popup-confirm-or-cycle-sub-mode behavior lives at the
                      // HardwareKeyboard level instead of in this
                      // Shortcuts/Actions pair.
                      SingleActivator(LogicalKeyboardKey.escape): _PopupDismissIntent(),
                      // Only swallows the Tab that _handleHardwareKeyEvent just
                      // used to confirm a popup (see _tabConfirmedPopup); any other
                      // Tab is not claimed and keeps its normal focus traversal.
                      SingleActivator(LogicalKeyboardKey.tab): _PopupTabIntent(),
                      SingleActivator(LogicalKeyboardKey.tab, shift: true): _AutoApproveIntent(),
                    },
                    child: Actions(
                      actions: {
                        _PopupArrowDownIntent: _PopupCallbackAction<_PopupArrowDownIntent>(
                          isEnabledWhen: () => _popupHasRows,
                          onInvoke: (_) => _movePopupSelection(1),
                        ),
                        _PopupArrowUpIntent: _PopupCallbackAction<_PopupArrowUpIntent>(
                          isEnabledWhen: () => _popupHasRows,
                          onInvoke: (_) => _movePopupSelection(-1),
                        ),
                        // Always enabled (unlike the others): plain Enter
                        // always does SOMETHING — confirm the popup if one
                        // is open, otherwise send the message. Previously
                        // "Enter sends" lived in a separate inner
                        // Focus.onKeyEvent; folded in here instead of
                        // leaving two different key-handling mechanisms
                        // both racing to claim the same key.
                        _PopupEnterIntent: CallbackAction<_PopupEnterIntent>(
                          onInvoke: (_) {
                            if (_popupHasRows) {
                              _confirmPopupSelection();
                            } else {
                              _send();
                            }
                            return null;
                          },
                        ),
                        _PopupTabIntent: _PopupCallbackAction<_PopupTabIntent>(
                          isEnabledWhen: () => _tabConfirmedPopup,
                          onInvoke: (_) {
                            _tabConfirmedPopup = false;
                            return null;
                          },
                        ),
                        // Only here, and only where an agent answers: in any
                        // other field Shift+Tab goes to the previous one.
                        _AutoApproveIntent: _PopupCallbackAction<_AutoApproveIntent>(
                          isEnabledWhen: () => !_isCLIChat && ref.read(agentEnabledProvider),
                          onInvoke: (_) {
                            switchAutoApprove(
                              context,
                              ref,
                              on: !ref.read(agentAutoPermissionProvider),
                            );
                            return null;
                          },
                        ),
                        _PopupDismissIntent: _PopupCallbackAction<_PopupDismissIntent>(
                          isEnabledWhen: () => _popupActive,
                          onInvoke: (_) => _dismissAnyPopup(),
                        ),
                      },
                      child: TextField(
                          controller: _controller,
                          focusNode: _focusNode,
                          enabled: !taskLocksInput,
                          maxLines: null,
                          textInputAction: TextInputAction.newline,
                          style: TextStyle(
                            fontSize: 14,
                            color: MemoTheme.of(context).textMain,
                            height: 1.5,
                          ),
                          decoration: InputDecoration(
                            hintText: taskLocksInput
                                ? L10n.t('task_running_hint')
                                : '${L10n.t('type_message')} (/)',
                            hintStyle: TextStyle(
                              color: MemoTheme.of(context).textDim,
                            ),
                            // The app-wide inputDecorationTheme sets filled:true
                            // + an OutlineInputBorder for every state. Setting
                            // only `border` here leaves enabledBorder/
                            // focusedBorder/disabledBorder + the fill leaking in
                            // from the theme, so the TextField painted its own
                            // filled, rounded, bordered box *inside* this
                            // widget's hand-rolled container — two concentric
                            // "text boxes", most visible once a running task
                            // disables the field. Neutralise the whole themed
                            // decoration; the outer Container owns the frame.
                            filled: false,
                            border: InputBorder.none,
                            enabledBorder: InputBorder.none,
                            focusedBorder: InputBorder.none,
                            disabledBorder: InputBorder.none,
                            errorBorder: InputBorder.none,
                            focusedErrorBorder: InputBorder.none,
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 14,
                              vertical: 12,
                            ),
                            isDense: true,
                          ),
                        ),
                      ),
                    ),
                  ));

            // ─── Send / Stop / Pause-task Button ──────
            final showStop = isBusy || taskLocksInput;
            // Round in the designs whose bar is a rounded card.
            final sendRadius = BorderRadius.circular(
              switch (MemoTheme.design.messages) {
                MessageLayout.page || MessageLayout.messenger => 21,
                _ => MemoTheme.radiusSm,
              },
            );
            final sendOrStop = AnimatedContainer(
                duration: const Duration(milliseconds: 150),
                child: Material(
                  color: showStop ? MemoTheme.red : MemoTheme.accent,
                  borderRadius: sendRadius,
                  child: InkWell(
                    onTap: isBusy
                        ? () {
                              // Stopping is also the end of what waits.
                              _takeBackQueued();
                              _whatsappStopped = true;
                              _whatsappCancelToken?.cancel();
                              ref
                                  .read(messagesProvider.notifier)
                                  .stopStreaming();
                            }
                        : taskLocksInput
                            ? () {
                                ref
                                    .read(runningTasksProvider.notifier)
                                    .pause(sdTask.listId);
                              }
                            : _send,
                    borderRadius: sendRadius,
                    child: SizedBox(
                      width: MemoTheme.design.shadows ? 42 : 36,
                      height: MemoTheme.design.shadows ? 42 : 36,
                      child: showStop
                          ? Icon(
                              taskLocksInput && !isBusy
                                  ? Icons.pause_rounded
                                  : Icons.stop_rounded,
                              size: 22,
                              color: MemoTheme.of(context).textInverse,
                            )
                          : Icon(
                              Icons.send_rounded,
                              size: 20,
                              color: MemoTheme.of(context).textInverse,
                            ),
                    ),
                  ),
                ),
              );

            // While Memo answers, Enter lets the message wait. The keyboard of a
            // phone has no such key, so there is a button too.
            final send = Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (isBusy && !taskLocksInput && !whatsAppMode)
                  ValueListenableBuilder<TextEditingValue>(
                    valueListenable: _controller,
                    builder: (context, value, _) => value.text.trim().isEmpty
                        ? const SizedBox.shrink()
                        : IconButton(
                            key: const Key('queue_message'),
                            tooltip: L10n.t('queued_send_later'),
                            onPressed: _send,
                            icon: const Icon(Icons.schedule_send_outlined, size: 20),
                            color: MemoTheme.accent,
                          ),
                  ),
                sendOrStop,
              ],
            );

            // New-chat screen: the text on top, then one row with the actions on the
            // left and the model picker + send on the right, at any width.
            if (widget.landing) {
              return Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  field,
                  const SizedBox(height: 8),
                  Row(
                    children: [
                      Expanded(
                        child: SingleChildScrollView(
                          scrollDirection: Axis.horizontal,
                          child: Row(
                            mainAxisSize: MainAxisSize.min,
                            crossAxisAlignment: CrossAxisAlignment.center,
                            children: actions,
                          ),
                        ),
                      ),
                      // Not Flexible: next to the Expanded actions it split the free
                      // space with them and kept only its own width, leaving a gap at
                      // the right end so the send button did not sit at the edge.
                      if (widget.modelPicker != null) ...[
                        const SizedBox(width: 8),
                        widget.modelPicker!,
                      ],
                      const SizedBox(width: 10),
                      send,
                    ],
                  ),
                ],
              );
            }

            if (narrow) {
              return Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  field,
                  const SizedBox(height: 8),
                  Row(
                    children: [
                      // Scrollable rather than a plain Row: with Beta on
                      // (voice button) plus a recording/transcribing status
                      // label, the action set can still outgrow a phone
                      // width even on its own row.
                      Expanded(
                        child: SingleChildScrollView(
                          scrollDirection: Axis.horizontal,
                          child: Row(
                            mainAxisSize: MainAxisSize.min,
                            crossAxisAlignment: CrossAxisAlignment.center,
                            children: actions,
                          ),
                        ),
                      ),
                      const SizedBox(width: 12),
                      send,
                    ],
                  ),
                ],
              );
            }

            return Row(
              crossAxisAlignment: CrossAxisAlignment.end,
              children: [
                ...actions,
                const SizedBox(width: 8),
                Expanded(child: field),
                const SizedBox(width: 12),
                send,
              ],
            );
            },
          ),
          ),
        ),
        ),
          ),
        ),
      ],
    );
  }

  /// Told already since the app started.
  static bool _saidOtherVoiceEngine = false;

  /// The chosen engine cannot run on this device: say what is used instead.
  void _sayOtherVoiceEngine(WidgetRef ref) {
    final engine = ref.read(liveModeConfigProvider).valueOrNull?.activeEngine;
    if (_saidOtherVoiceEngine || voiceEngineRunsHere(engine)) return;
    _saidOtherVoiceEngine = true;
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(
        content: Text(L10n.t('live_mode_not_here', {'engine': L10n.t('live_mode_engine_$engine')})),
        duration: const Duration(seconds: 8),
      ),
    );
  }

  /// Local/ElevenLabs/Custom's discrete VAD -> transcribe -> chat ->
  /// synthesize loop — unchanged behavior, just extracted out of build() so
  /// it sits alongside its native-engine sibling below.
  List<Widget> _buildDiscreteVoiceControls(WidgetRef ref) {
    final voiceState = ref.watch(voiceModeProvider);
    final active = voiceState != VoiceModeState.idle;
    return [
      _InputIconButton(
        icon: active ? Icons.record_voice_over : Icons.record_voice_over_outlined,
        tooltip: active ? L10n.t('voice_mode_stop') : L10n.t('voice_mode_start'),
        disabled: false,
        iconColor: switch (voiceState) {
          VoiceModeState.idle => null,
          VoiceModeState.listening => MemoTheme.accent,
          VoiceModeState.thinking => MemoTheme.warningOrange,
          VoiceModeState.speaking => MemoTheme.accent,
        },
        onTap: () {
          if (!active) _sayOtherVoiceEngine(ref);
          ref.read(voiceModeProvider.notifier).toggle();
        },
      ),
      if (voiceState != VoiceModeState.idle)
        Padding(
          padding: const EdgeInsets.only(left: 8),
          child: Text(
            switch (voiceState) {
              VoiceModeState.idle => '',
              VoiceModeState.listening => L10n.t('live_screen_state_listening'),
              VoiceModeState.thinking => L10n.t('live_screen_state_thinking'),
              VoiceModeState.speaking => L10n.t('live_screen_state_speaking'),
            },
            style: TextStyle(fontSize: 12, color: MemoTheme.accent),
          ),
        ),
    ];
  }

  /// Google Live/OpenAI Realtime's full-duplex native session — real mic
  /// capture streamed continuously to the backend, real playback of
  /// whatever audio comes back (see live_realtime_session_provider.dart).
  /// Errors already reach the app-wide toast via the notifier's own
  /// _setError, so the label here only reflects connecting/connected —
  /// error/closed collapse back to the idle-looking start button rather
  /// than getting stuck showing a stale error label forever.
  List<Widget> _buildRealtimeVoiceControls(WidgetRef ref) {
    final session = ref.watch(liveRealtimeSessionProvider);
    final active = session.status == LiveRealtimeSessionStatus.connecting ||
        session.status == LiveRealtimeSessionStatus.connected;
    return [
      _InputIconButton(
        icon: active ? Icons.record_voice_over : Icons.record_voice_over_outlined,
        tooltip: active ? L10n.t('live_realtime_stop') : L10n.t('live_realtime_start'),
        disabled: session.status == LiveRealtimeSessionStatus.connecting,
        iconColor: switch (session.status) {
          LiveRealtimeSessionStatus.connected => MemoTheme.accent,
          LiveRealtimeSessionStatus.connecting => MemoTheme.warningOrange,
          _ => null,
        },
        onTap: () {
          final notifier = ref.read(liveRealtimeSessionProvider.notifier);
          if (active) {
            notifier.disconnect();
          } else {
            final engine = ref.read(liveModeConfigProvider).valueOrNull?.activeEngine ?? 'google_live';
            notifier.connect(engine);
          }
        },
      ),
      if (session.status == LiveRealtimeSessionStatus.connecting ||
          session.status == LiveRealtimeSessionStatus.connected)
        Padding(
          padding: const EdgeInsets.only(left: 8),
          child: Text(
            session.status == LiveRealtimeSessionStatus.connecting
                ? L10n.t('live_realtime_state_connecting')
                : L10n.t('live_realtime_state_connected'),
            style: TextStyle(fontSize: 12, color: MemoTheme.accent),
          ),
        ),
    ];
  }
}

class _InputIconButton extends StatelessWidget {
  final IconData icon;
  final String tooltip;
  final VoidCallback onTap;
  final bool disabled;
  final Color? iconColor;

  /// Also the right mouse button.
  final VoidCallback? onLongPress;

  const _InputIconButton({
    required this.icon,
    required this.tooltip,
    required this.onTap,
    this.onLongPress,
    this.disabled = false,
    this.iconColor,
  });

  @override
  Widget build(BuildContext context) {
    return Tooltip(
      message: tooltip,
      child: InkWell(
        onTap: disabled ? null : onTap,
        onLongPress: disabled ? null : onLongPress,
        onSecondaryTap: disabled ? null : onLongPress,
        borderRadius: BorderRadius.circular(8),
        child: Padding(
          padding: const EdgeInsets.all(8),
          child: Icon(
            icon,
            size: 20,
            color: iconColor ?? (disabled
                ? MemoTheme.of(context).textDim.withValues(alpha: 0.3)
                : MemoTheme.of(context).textDim),
          ),
        ),
      ),
    );
  }
}

// ─── Recording indicator dot ─────────────────────────────────────

class _RecordingDot extends StatefulWidget {
  @override
  State<_RecordingDot> createState() => _RecordingDotState();
}

class _RecordingDotState extends State<_RecordingDot>
    with SingleTickerProviderStateMixin {
  late final AnimationController _ctrl;

  @override
  void initState() {
    super.initState();
    _ctrl = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 800),
    )..repeat(reverse: true);
  }

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return FadeTransition(
      opacity: _ctrl,
      child: Container(
        width: 8,
        height: 8,
        decoration: BoxDecoration(
          shape: BoxShape.circle,
          color: MemoTheme.red,
        ),
      ),
    );
  }
}

// ─── OpenRouter Model Browser Dialog ───────────────────────────

class _OpenRouterModelDialog extends StatefulWidget {
  final List<Map<String, dynamic>> models;
  const _OpenRouterModelDialog({required this.models});

  @override
  State<_OpenRouterModelDialog> createState() => _OpenRouterModelDialogState();
}

class _OpenRouterModelDialogState extends State<_OpenRouterModelDialog> {
  late List<Map<String, dynamic>> _filtered;
  final _searchCtrl = TextEditingController();

  @override
  void initState() {
    super.initState();
    // Show free models first, then sort by name
    _filtered = List.from(widget.models);
    _filtered.sort((a, b) {
      final af = (a['is_free'] as bool?) ?? false;
      final bf = (b['is_free'] as bool?) ?? false;
      if (af != bf) return af ? -1 : 1;
      return ((a['name'] as String?) ?? '').compareTo(
        (b['name'] as String?) ?? '',
      );
    });
  }

  @override
  void dispose() {
    _searchCtrl.dispose();
    super.dispose();
  }

  void _filter(String q) {
    final query = q.toLowerCase();
    setState(() {
      if (query.isEmpty) {
        _filtered = List.from(widget.models);
      } else {
        _filtered = widget.models.where((m) {
          final id = ((m['id'] as String?) ?? '').toLowerCase();
          final name = ((m['name'] as String?) ?? '').toLowerCase();
          return id.contains(query) || name.contains(query);
        }).toList();
      }
      _filtered.sort((a, b) {
        final af = (a['is_free'] as bool?) ?? false;
        final bf = (b['is_free'] as bool?) ?? false;
        if (af != bf) return af ? -1 : 1;
        return ((a['name'] as String?) ?? '').compareTo(
          (b['name'] as String?) ?? '',
        );
      });
    });
  }

  String _priceStr(double p) {
    if (p == 0) return L10n.t('free');
    if (p < 0.000001) return '\$${p.toStringAsExponential(1)}/tkn';
    return '\$${p.toStringAsFixed(7)}/tkn';
  }

  String _contextStr(int? ctx) {
    if (ctx == null || ctx == 0) return '';
    if (ctx >= 1000000) return '${(ctx / 1000).toStringAsFixed(0)}K';
    if (ctx >= 1000) return '${(ctx ~/ 1000)}K';
    return '$ctx';
  }

  @override
  Widget build(BuildContext context) {
    return Dialog(
      insetPadding: const EdgeInsets.symmetric(horizontal: 32, vertical: 24),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          // Header
          Container(
            padding: const EdgeInsets.fromLTRB(20, 16, 20, 8),
            child: Row(
              children: [
                const Icon(Icons.model_training, size: 20),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    L10n.t('openrouter_models'),
                    style: const TextStyle(
                        fontSize: 16, fontWeight: FontWeight.w600),
                  ),
                ),
                Text(
                  L10n.t('model_count', {'count': '${widget.models.length}'}),
                  style: TextStyle(fontSize: 12, color: Colors.grey[500]),
                ),
              ],
            ),
          ),
          // Search
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 20),
            child: TextField(
              controller: _searchCtrl,
              decoration: InputDecoration(
                hintText: L10n.t('model_search'),
                prefixIcon: const Icon(Icons.search, size: 20),
                isDense: true,
                contentPadding: const EdgeInsets.symmetric(vertical: 8),
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(8),
                ),
              ),
              onChanged: _filter,
            ),
          ),
          const SizedBox(height: 8),
          // Model list
          Flexible(
            child: ListView.builder(
              shrinkWrap: true,
              itemCount: _filtered.length,
              padding: const EdgeInsets.symmetric(horizontal: 12),
              itemBuilder: (ctx, i) {
                final m = _filtered[i];
                final id = (m['id'] as String?) ?? '';
                final name = (m['name'] as String?) ?? id;
                final isFree = (m['is_free'] as bool?) ?? false;
                final promptPrice =
                    (m['prompt_price'] as num?)?.toDouble() ?? 0;
                final ctxLen = m['context_length'] as int?;

                return Card(
                  margin: const EdgeInsets.only(bottom: 4),
                  child: ListTile(
                    dense: true,
                    leading: Icon(
                      isFree ? Icons.check_circle : Icons.monetization_on,
                      size: 18,
                      color: isFree ? MemoTheme.green : MemoTheme.warningOrange,
                    ),
                    title: Text(
                      id,
                      style: const TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w500,
                        fontFamily: MemoTheme.monoFont,
                      ),
                    ),
                    subtitle: Text(
                      [
                        if (name != id) name,
                        if (ctxLen != null && ctxLen > 0) _contextStr(ctxLen),
                        _priceStr(promptPrice),
                      ].join(' · '),
                      style: TextStyle(fontSize: 11, color: Colors.grey[500]),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                    trailing: const Icon(Icons.arrow_forward_ios, size: 14),
                    onTap: () => Navigator.of(context).pop(id),
                  ),
                );
              },
            ),
          ),
          // Footer
          Container(
            padding: const EdgeInsets.fromLTRB(20, 8, 20, 12),
            child: Row(
              children: [
                Text(
                  L10n.t('free_paid_legend'),
                  style: TextStyle(fontSize: 11, color: Colors.grey[500]),
                ),
                const Spacer(),
                TextButton(
                  onPressed: () => Navigator.of(context).pop(),
                  child: Text(L10n.t('cancel')),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

/// A message that waits for the answer to finish, above the composer.
class _QueuedMessageRow extends StatelessWidget {
  const _QueuedMessageRow({required this.text, required this.onCancel});

  final String text;
  final VoidCallback onCancel;

  @override
  Widget build(BuildContext context) {
    final c = MemoTheme.of(context);
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 0),
      child: Row(
        children: [
          Icon(Icons.schedule, size: 14, color: c.textMuted),
          const SizedBox(width: 6),
          Text(
            L10n.t('queued_label'),
            style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: c.textMuted),
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              text.replaceAll('\n', ' '),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 13, color: c.textMain),
            ),
          ),
          IconButton(
            icon: const Icon(Icons.close, size: 16),
            color: c.textMuted,
            tooltip: L10n.t('queued_cancel'),
            onPressed: onCancel,
          ),
        ],
      ),
    );
  }
}

/// "/" dropdown for a CLI chat: the CLI's own commands, with a source badge
/// (project / user / skill / builtin) so it's clear where each one comes
/// from — a project command and a same-named personal one are genuinely
/// different things, and knowing which is about to run matters when the
/// command can edit files and run shell commands.
class _CLICommandPopup extends StatelessWidget {
  final List<CLICommand> commands;
  final int selectedIndex;
  final ValueChanged<int> onSelect;

  const _CLICommandPopup({
    required this.commands,
    required this.selectedIndex,
    required this.onSelect,
  });

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    if (commands.isEmpty) {
      return Container(
        margin: const EdgeInsets.symmetric(horizontal: 16),
        decoration: BoxDecoration(
          color: theme.bgApp,
          borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
          border: Border.all(color: theme.borderSoft),
          boxShadow: MemoTheme.shadowMd,
        ),
        padding: const EdgeInsets.all(16),
        child: Text(
          L10n.t('cli_command_none'),
          style: TextStyle(fontSize: 13, color: theme.textDim, height: 1.4),
        ),
      );
    }

    return Container(
      margin: const EdgeInsets.symmetric(horizontal: 16),
      constraints: const BoxConstraints(maxHeight: 280),
      decoration: BoxDecoration(
        color: theme.bgApp,
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        border: Border.all(color: theme.borderSoft),
        boxShadow: MemoTheme.shadowMd,
      ),
      child: ClipRRect(
        borderRadius: BorderRadius.circular(MemoTheme.radiusMd),
        child: ListView.builder(
          padding: const EdgeInsets.symmetric(vertical: 4),
          shrinkWrap: true,
          itemCount: commands.length,
          itemBuilder: (context, index) {
            final cmd = commands[index];
            final isSelected = index == selectedIndex;
            return InkWell(
              onTap: () => onSelect(index),
              child: Container(
                color: isSelected ? theme.bgElement : Colors.transparent,
                padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 9),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(Icons.terminal_rounded,
                        size: 15,
                        color: isSelected ? MemoTheme.accent : theme.textDim),
                    const SizedBox(width: 9),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Row(
                            children: [
                              Flexible(
                                child: Text(
                                  cmd.slash,
                                  style: TextStyle(
                                    fontSize: 13,
                                    fontWeight: FontWeight.w600,
                                    color: theme.textMain,
                                  ),
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                ),
                              ),
                              if (cmd.source.isNotEmpty) ...[
                                const SizedBox(width: 7),
                                _CLICommandSourceBadge(source: cmd.source),
                              ],
                            ],
                          ),
                          if (cmd.description.isNotEmpty) ...[
                            const SizedBox(height: 2),
                            Text(
                              cmd.description,
                              style: TextStyle(fontSize: 11.5, color: theme.textDim),
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ],
                        ],
                      ),
                    ),
                  ],
                ),
              ),
            );
          },
        ),
      ),
    );
  }
}

class _CLICommandSourceBadge extends StatelessWidget {
  final String source;

  const _CLICommandSourceBadge({required this.source});

  @override
  Widget build(BuildContext context) {
    final theme = MemoTheme.of(context);
    // Keys are the backend's Source values; an unrecognized one falls back
    // to showing the raw value rather than vanishing.
    const labelKeys = {
      'project': 'cli_command_src_project',
      'user': 'cli_command_src_user',
      'skill': 'cli_command_src_skill',
      'builtin': 'cli_command_src_builtin',
    };
    final key = labelKeys[source];
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
      decoration: BoxDecoration(
        color: theme.bgElement,
        borderRadius: BorderRadius.circular(4),
      ),
      child: Text(
        key != null ? L10n.t(key) : source,
        style: TextStyle(
          fontSize: 9.5,
          fontWeight: FontWeight.w600,
          letterSpacing: 0.3,
          color: theme.textDim,
        ),
      ),
    );
  }
}

