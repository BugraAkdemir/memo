/// Pure rules for the setup wizard: which steps exist, which are required and
/// which are done. Everything is computed from a [SetupSnapshot] of the real
/// application state (active provider, local models, mail accounts, the twin
/// reply model), never from a separate "progress" record, so it stays right when
/// something is changed elsewhere. Only what the application cannot know is kept
/// in between: the open page and the unfinished answers ([SetupDraft]).
library;

import 'dart:convert';

/// The ways to a model on the model step. Agents: none, Memo only serves a coding
/// agent that has its own.
const setupLocal = 'local';
const setupApi = 'api';
const setupSubscriptions = 'subscriptions';
const setupAgents = 'agents';
const setupConnections = {setupLocal, setupApi, setupSubscriptions, setupAgents};

/// The provider the setup proposes for a free key: a Google account is enough and
/// the free quota is a generous one.
const setupFreeKeyProvider = 'gemini';

/// Every step, in the order the wizard shows them.
enum SetupStepId {
  languageTheme,
  model,
  embedding,
  persona,
  mail,
  mailModel,
  decision,
  memory,
  voiceImage,
  channels,
  briefing,
  permissions,
  summary,
}

const setupStepOrder = <SetupStepId>[
  SetupStepId.languageTheme,
  SetupStepId.model,
  SetupStepId.embedding,
  SetupStepId.persona,
  SetupStepId.mail,
  SetupStepId.mailModel,
  SetupStepId.decision,
  SetupStepId.memory,
  SetupStepId.voiceImage,
  SetupStepId.channels,
  SetupStepId.briefing,
  SetupStepId.permissions,
  SetupStepId.summary,
];

/// What the wizard needs to know about the app to judge its steps.
class SetupSnapshot {
  final bool hasActiveProvider;
  final int localChatModels;
  final bool hasEmbeddingModel;
  final int mailAccounts;
  final bool mailReplyModelSet;

  /// There is a provider that can write mail replies. Without one there is
  /// nothing to choose, so the choice cannot be demanded.
  final bool replyWriterAvailable;

  /// A chat model is on its way. It does not complete the model step, but there
  /// is no reason to hold the person on that page meanwhile.
  final bool chatModelDownloading;

  /// Memo is only wanted for the memory and the tools of a coding agent, which
  /// brings its own model.
  final bool agentsOnly;

  /// The small memory model is on its way.
  final bool embeddingDownloading;

  /// The morning briefing is switched on.
  final bool briefingOn;

  const SetupSnapshot({
    this.hasActiveProvider = false,
    this.localChatModels = 0,
    this.hasEmbeddingModel = false,
    this.mailAccounts = 0,
    this.mailReplyModelSet = false,
    this.replyWriterAvailable = true,
    this.briefingOn = false,
    this.chatModelDownloading = false,
    this.embeddingDownloading = false,
    this.agentsOnly = false,
  });

  bool get hasModel => hasActiveProvider || localChatModels > 0;
  bool get hasMail => mailAccounts > 0;
}

enum SetupStepState {
  /// Required and finished, or optional and finished.
  done,

  /// Required and not finished: blocks "finish".
  requiredTodo,

  /// Optional and not (known to be) done.
  optional,

  /// Does not apply right now (the reply model without a mail account).
  notApplicable,
}

bool _required(SetupStepId id, SetupSnapshot s) => switch (id) {
  SetupStepId.model => !s.agentsOnly,
  // Mail can only be answered with a model chosen for it.
  SetupStepId.mailModel => s.hasMail && s.replyWriterAvailable,
  _ => false,
};

/// Whether the snapshot satisfies the step. Steps whose result lives outside
/// the snapshot yet (later units) report false, which is harmless: they are
/// optional.
bool _complete(SetupStepId id, SetupSnapshot s) => switch (id) {
  SetupStepId.model => s.hasModel,
  SetupStepId.embedding => s.hasEmbeddingModel,
  SetupStepId.mail => s.hasMail,
  SetupStepId.mailModel => s.hasMail && s.mailReplyModelSet,
  SetupStepId.briefing => s.briefingOn,
  _ => false,
};

SetupStepState stepState(SetupStepId id, SetupSnapshot s) {
  if (id == SetupStepId.mailModel && !s.hasMail) {
    return SetupStepState.notApplicable;
  }
  if (_complete(id, s)) return SetupStepState.done;
  return _required(id, s)
      ? SetupStepState.requiredTodo
      : SetupStepState.optional;
}

/// Whether "next" stays off on this step until it is done.
bool blocksNextStep(SetupStepId id, SetupSnapshot s) =>
    stepState(id, s) == SetupStepState.requiredTodo &&
    !(id == SetupStepId.model && s.chatModelDownloading);

List<SetupStepId> requiredSteps(SetupSnapshot s) => [
  for (final id in setupStepOrder)
    if (_required(id, s)) id,
];

List<SetupStepId> missingRequiredSteps(SetupSnapshot s) => [
  for (final id in requiredSteps(s))
    if (!_complete(id, s)) id,
];

bool canFinishSetup(SetupSnapshot s) => missingRequiredSteps(s).isEmpty;

/// The steps to show right now: the reply-model step only appears once mail is
/// connected, and always right after the mail step.
List<SetupStepId> visibleSteps(SetupSnapshot s) => [
  for (final id in setupStepOrder)
    if (stepState(id, s) != SetupStepState.notApplicable) id,
];

/// What the summary says about a step.
enum SetupSummaryState {
  missing,
  downloading,
  done,

  /// Opened, but the app cannot tell what was decided there.
  reviewed,
  skipped,
}

/// Steps whose result the app can look up, so that opening the page alone never
/// counts as having done it.
const _knownResult = {
  SetupStepId.model,
  SetupStepId.embedding,
  SetupStepId.mail,
  SetupStepId.mailModel,
  SetupStepId.briefing,
};

SetupSummaryState summaryStateOf(
  SetupStepId id,
  SetupSnapshot s,
  Set<SetupStepId> visited,
) {
  final state = stepState(id, s);
  if (state == SetupStepState.done || id == SetupStepId.languageTheme) {
    return SetupSummaryState.done;
  }
  if ((id == SetupStepId.model && s.chatModelDownloading) ||
      (id == SetupStepId.embedding && s.embeddingDownloading)) {
    return SetupSummaryState.downloading;
  }
  if (state == SetupStepState.requiredTodo) return SetupSummaryState.missing;
  return visited.contains(id) && !_knownResult.contains(id)
      ? SetupSummaryState.reviewed
      : SetupSummaryState.skipped;
}

/// The part of a setup in progress that exists nowhere else: which page is open,
/// which ones were looked at and the answers that are only written at the end.
/// Kept on this device, so closing Memo in the middle loses nothing.
class SetupDraft {
  final SetupStepId step;
  final Set<SetupStepId> visited;

  /// The way to a model that was picked, null while none was.
  final String? connection;
  final String name;

  /// The chosen persona's key, 'custom' for the person's own words, null while
  /// that page is untouched.
  final String? persona;
  final String customPersona;

  const SetupDraft({
    this.step = SetupStepId.languageTheme,
    this.visited = const {SetupStepId.languageTheme},
    this.connection,
    this.name = '',
    this.persona,
    this.customPersona = '',
  });

  /// Steps by name, not by number: an update may add or move a page.
  String encode() => jsonEncode({
    'step': step.name,
    'visited': [for (final id in visited) id.name],
    'connection': connection,
    'name': name,
    'persona': persona,
    'custom_persona': customPersona,
  });

  /// Anything unreadable starts the setup at its first page.
  factory SetupDraft.decode(String? raw) {
    Object? data;
    try {
      data = jsonDecode(raw ?? '');
    } on FormatException {
      return const SetupDraft();
    }
    if (data is! Map) return const SetupDraft();
    final map = data;
    String? text(String key) {
      final value = map[key];
      return value is String ? value : null;
    }

    final ids = SetupStepId.values.asNameMap();
    final visited = map['visited'];
    return SetupDraft(
      step: ids[text('step')] ?? SetupStepId.languageTheme,
      visited: {
        SetupStepId.languageTheme,
        if (visited is List) ...visited.map((v) => ids[v]).nonNulls,
      },
      connection: setupConnections.contains(map['connection'])
          ? text('connection')
          : null,
      name: text('name') ?? '',
      persona: text('persona'),
      customPersona: text('custom_persona') ?? '',
    );
  }
}
