import '../models/twin.dart';
import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart' show kIsWeb, visibleForTesting;

import 'friendly_error.dart';
import 'l10n.dart';
import 'local_key.dart';
import 'sse_stream.dart';
import '../models/agent.dart';
import '../models/answer_memory.dart';
import '../models/browser_frame.dart';
import '../models/browser_install_progress.dart';
import '../models/calendar_event.dart';
import '../models/chat.dart';
import '../models/chat_turn.dart';
import '../models/cli_command.dart';
import '../models/data_notice.dart';
import '../models/gpu_info.dart';
import '../models/image_config.dart';
import '../models/live_mode_config.dart';
import '../models/live_mode_engine_config.dart';
import '../models/local_model.dart';
import '../models/minimal_mode_overrides.dart';
import '../models/orchestra_config.dart';
import '../models/project_status.dart';
import '../models/provider_config.dart';
import '../models/context_report.dart';
import '../models/engine_install.dart';
import '../models/provider_models.dart';
import '../models/subscriptions.dart';
import '../models/server_browse_entry.dart';
import '../models/dev_gateway.dart';
import '../models/mcp.dart';
import '../models/memory_lifecycle.dart';
import '../models/dream.dart';
import '../models/swarm.dart';
import '../models/task_list.dart';
import '../models/subagent.dart';
import '../models/tts_provider_config.dart';
import '../models/stt_provider_config.dart';
import '../models/tts_voice.dart';
import '../models/usage_stats.dart';
import '../models/voice_input.dart';
import '../models/mail.dart';

/// Result of GET /api/setup/status — the unauthenticated first-run probe.
class SetupStatus {
  final bool needsSetup;
  final String authMode;

  /// True when the request reached the backend over the loopback
  /// interface (127.0.0.1/::1 source) — mirrors the backend's
  /// remoteAuthOK trust model: such requests need no credential at all,
  /// so the auth gate can be skipped entirely instead of asking for a
  /// password the backend would never check. Absent on old backends.
  final bool loopback;

  /// Opaque identifier for the install this response came from — random
  /// per install, gone when its data directory is wiped (see
  /// internal/app/install_id.go). Lets a client notice that the backend
  /// it saved credentials against was reinstalled, or that it is now
  /// pointed at a different Memo entirely. Empty on older backends and
  /// whenever the server could not persist one, so callers must treat ''
  /// as "unknown", never as a mismatch.
  final String installId;

  /// True when this client has to send the setup code the server's computer
  /// shows before it may create the first account. False on older backends.
  final bool setupCodeRequired;

  SetupStatus({
    required this.needsSetup,
    required this.authMode,
    required this.loopback,
    this.installId = '',
    this.setupCodeRequired = false,
  });

  factory SetupStatus.fromJson(Map<String, dynamic> json) => SetupStatus(
        needsSetup: json['needs_setup'] as bool? ?? false,
        authMode: json['auth_mode'] as String? ?? 'token',
        loopback: json['loopback'] as bool? ?? false,
        installId: json['install_id'] as String? ?? '',
        setupCodeRequired: json['setup_code_required'] as bool? ?? false,
      );
}

/// What the backend asks of a new password (internal/app/remote_auth.go).
/// Never checked when signing in: older, shorter passwords keep working.
const minPasswordLength = 10;

/// Does the backend require auth for this client right now?
enum ApiAuthStatus { ok, unauthorized, down }

/// Result of a successful password login.
class LoginResult {
  final String sessionToken;
  final String role;
  final AccountPermissions permissions;
  LoginResult({
    required this.sessionToken,
    required this.role,
    required this.permissions,
  });
}

/// The granular per-account checkbox list (Faz 5.1.1, yapacam.md) — mirrors
/// backend's config.AccountPermissions field-for-field. Only ever meaningful
/// for a "user"-role account; an "admin" session's effective permissions are
/// always [AccountPermissions.allTrue] regardless of what's stored, so
/// client code gating UI on this should check role == 'user' first (see
/// myPermissionsProvider) rather than relying on this alone.
class AccountPermissions {
  final bool models;
  final bool memory;
  final bool agent;
  final bool calendar;
  final bool whatsapp;
  final bool telegram;
  final bool routines;

  const AccountPermissions({
    this.models = false,
    this.memory = false,
    this.agent = false,
    this.calendar = false,
    this.whatsapp = false,
    this.telegram = false,
    this.routines = false,
  });

  static const allTrue = AccountPermissions(
    models: true,
    memory: true,
    agent: true,
    calendar: true,
    whatsapp: true,
    telegram: true,
    routines: true,
  );

  factory AccountPermissions.fromJson(Map<String, dynamic>? json) {
    if (json == null) return const AccountPermissions();
    return AccountPermissions(
      models: json['models'] as bool? ?? false,
      memory: json['memory'] as bool? ?? false,
      agent: json['agent'] as bool? ?? false,
      calendar: json['calendar'] as bool? ?? false,
      whatsapp: json['whatsapp'] as bool? ?? false,
      telegram: json['telegram'] as bool? ?? false,
      routines: json['routines'] as bool? ?? false,
    );
  }

  Map<String, dynamic> toJson() => {
        'models': models,
        'memory': memory,
        'agent': agent,
        'calendar': calendar,
        'whatsapp': whatsapp,
        'telegram': telegram,
        'routines': routines,
      };
}

/// The name in `attachment; filename="…"` as internal/webserver writes it: quoted by Go,
/// in UTF-8. A header arrives here as Latin-1.
@visibleForTesting
String sharedFileName(String disposition) {
  final quoted = RegExp(r'filename="((?:[^"\\]|\\.)*)"').firstMatch(disposition)?.group(1) ?? '';
  final name = quoted.replaceAllMapped(RegExp(r'\\(.)'), (m) => m[1]!);
  if (name.runes.any((r) => r > 0xff)) return name;
  return utf8.decode(latin1.encode(name), allowMalformed: true);
}

/// Memo Go backend REST API client.
/// Connects to headless Go server on localhost (plain HTTP, no TLS).
class MemoApiClient {
  late final Dio _dio;
  final String baseUrl;

  /// Called whenever _applyRemoteToken learns a (possibly new) token, so
  /// the caller can persist it for the next app launch — see the
  /// savedRemoteToken constructor parameter for why this closes BUG-L5.
  final void Function(String token)? onRemoteTokenLearned;

  Dio get dio => _dio;

  /// savedRemoteToken is whatever token this client learned and persisted
  /// on a previous run (BUG-L5 fix): if ngrok auto-start is on,
  /// Startup() rebinds the backend straight to 0.0.0.0 (token-gated)
  /// before this client ever gets a chance to call
  /// getRemoteAccess()/setRemoteAccess() and learn the token fresh — so
  /// its very first request after a restart would otherwise always 401.
  /// The token is stable across restarts (internal/app/remote.go only
  /// generates one if RemoteAccess.Token is still empty), so applying the
  /// last-known value immediately, before any request is made, closes
  /// that window in the common case (remote access left configured the
  /// same way between launches). A stale/rotated token still just 401s,
  /// exactly like before this fix — no worse, and self-corrects the next
  /// time getRemoteAccess()/setRemoteAccess() is called.
  /// Native: a real TCP connect, so failing fast on an unreachable backend is
  /// right. Web: dio's adapter aborts any request whose response HEADERS have
  /// not arrived within this window and reports it as a connection timeout, so
  /// a perfectly healthy but slow endpoint (IMAP inbox over Gmail takes 3-6 s)
  /// showed "Internet connection issue" at 5 s (DT6-2). The browser reports a
  /// refused connection immediately on its own; here the limit only has to
  /// match how long a normal request may take.
  @visibleForTesting
  static Duration connectTimeoutFor({bool web = kIsWeb}) =>
      web ? const Duration(seconds: 120) : const Duration(seconds: 5);

  MemoApiClient({
    required this.baseUrl,
    String? savedRemoteToken,
    this.onRemoteTokenLearned,
  }) {
    _dio = Dio(
      BaseOptions(
        baseUrl: baseUrl,
        connectTimeout: connectTimeoutFor(),
        receiveTimeout: const Duration(seconds: 120),
        headers: {'Content-Type': 'application/json'},
      ),
    );
    addLocalKey(_dio);
    if (savedRemoteToken != null && savedRemoteToken.isNotEmpty) {
      _dio.options.headers['X-Memo-Token'] = savedRemoteToken;
    }
  }

  /// The backend now requires X-Memo-Token on every request once remote
  /// access is enabled (LAN mode or ngrok both rebind the server to
  /// 0.0.0.0) — this desktop client talks to the same single port, so it
  /// needs the token too, exactly like the mobile client already does.
  /// Captured from getRemoteAccess()/setRemoteAccess() responses, which
  /// include it (see _applyRemoteToken call sites below).
  void _applyRemoteToken(dynamic data) {
    if (data is Map &&
        data['token'] is String &&
        (data['token'] as String).isNotEmpty) {
      final token = data['token'] as String;
      _dio.options.headers['X-Memo-Token'] = token;
      onRemoteTokenLearned?.call(token);
    }
  }

  /// Runtime type guard — throws [Exception] instead of [TypeError] when
  /// the backend returns an unexpected response type.
  static T _guard<T>(dynamic data) {
    if (data is T) return data;
    throw Exception('Expected $T, got ${data.runtimeType}');
  }

  /// Runtime type guard for lists of typed elements.
  ///
  /// `data is List<E>` is unreliable for generic element types (Dart's
  /// generic reification means a `List<dynamic>` from JSON decoding
  /// structurally "is" almost anything), so a naive `.cast<E>()` on an
  /// unchecked list is *lazy*: a malformed element only throws a
  /// [TypeError] later, at whatever unrelated call site happens to
  /// iterate the list (a `.map()`/`.forEach()` far from here). This
  /// walks every element eagerly and throws a descriptive [Exception]
  /// right here, at the guard call site, if the shape doesn't match.
  static List<E> _guardList<E>(dynamic data) {
    if (data is! List) {
      throw Exception('Expected List, got ${data.runtimeType}');
    }
    for (var i = 0; i < data.length; i++) {
      if (data[i] is! E) {
        throw Exception(
          'Expected List<$E>, but element at index $i is '
          '${data[i].runtimeType}',
        );
      }
    }
    return data.cast<E>();
  }

  // ─── Chat ───────────────────────────────────────────────────────

  /// One SSE request, yielding decoded text lines (the `data: ` prefix is left
  /// intact — callers strip it).
  ///
  /// On native this is Dio's `ResponseType.stream`, unchanged. On **web** Dio's
  /// adapter cannot stream at all (it buffers the whole body and delivers it on
  /// `onLoad`), so we go straight to the Fetch API instead — see
  /// `sse_stream.dart`. The `utf8.decoder` + `LineSplitter` transform is
  /// identical on both paths, so every caller's line-parsing loop is unchanged.
  ///
  /// [dioReceiveTimeout] is a native-only knob (`Duration.zero` = never time
  /// out between chunks, for long-lived streams). The web path has no
  /// equivalent; callers that need an overall budget (e.g. the 300s generation
  /// limit) already enforce it Dart-side with `Stream.timeout` in
  /// chat_provider.dart, which wraps whatever this returns.
  Stream<String> _sseLines({
    required String path,
    required String method,
    Object? jsonBody,
    FormData? form,
    CancelToken? cancelToken,
    Duration? dioReceiveTimeout,
  }) async* {
    if (kIsWeb) {
      final headers = <String, String>{};
      _dio.options.headers.forEach((k, v) {
        if (v != null) headers[k] = v.toString();
      });
      if (method == 'GET') headers.remove('content-type');
      Object? body = jsonBody == null ? null : jsonEncode(jsonBody);
      if (form != null) {
        headers.removeWhere((k, _) => k.toLowerCase() == 'content-type');
        headers['content-type'] = 'multipart/form-data; boundary=${form.boundary}';
        body = await form.readAsBytes();
      }
      final base = _dio.options.baseUrl;
      final url = '${base.endsWith('/') ? base.substring(0, base.length - 1) : base}$path';
      yield* platformByteStream(
        url: url,
        method: method,
        headers: headers,
        body: body,
        cancelSignal: cancelToken?.whenCancel.then<void>((_) {}),
      ).transform(utf8.decoder).transform(const LineSplitter());
      return;
    }
    final response = await _dio.request(
      path,
      data: form ?? jsonBody,
      options: Options(
        method: method,
        responseType: ResponseType.stream,
        receiveTimeout: dioReceiveTimeout,
      ),
      cancelToken: cancelToken,
    );
    yield* (response.data.stream as Stream)
        .cast<List<int>>()
        .transform(utf8.decoder)
        .transform(const LineSplitter());
  }

  /// Send a message with streaming SSE. Yields [StreamChunk] with content and/or thinking.
  ///
  /// [chatId], when provided, is sent as `chat_id` so the backend writes
  /// into that exact chat via SendMessageStreamTo instead of whichever chat
  /// it considers globally "active" at the moment the request is handled —
  /// see PLAN_chatid_refactor.md Faz 4. Without it, a second client (e.g.
  /// internal/replcli's terminal REPL, which switches/creates chats on its
  /// own) can silently redirect this reply into the wrong chat.
  Stream<StreamChunk> sendMessageStream(
    String message, {
    String? chatId,
    CancelToken? cancelToken,
  }) async* {
    try {
      final lineStream = _sseLines(
        path: '/api/send/stream',
        method: 'POST',
        jsonBody: {
          'message': message,
          if (chatId != null && chatId.isNotEmpty) 'chat_id': chatId,
        },
        cancelToken: cancelToken,
      );

      await for (final line in lineStream) {
        if (!line.startsWith('data: ')) continue;
        final jsonStr = line.substring(6);

        // Decode in its own guard: only genuine JSON parse failures should be
        // skipped here. A backend error field must NOT be swallowed — that was
        // the bug where a failed Orchestra/agent run silently committed only its
        // "Şef planlıyor..." preamble and looked frozen.
        Map<String, dynamic> data;
        try {
          data = json.decode(jsonStr) as Map<String, dynamic>;
        } catch (_) {
          continue; // malformed chunk — skip
        }

        final err = data['error'];
        if (err is String && err.isNotEmpty) {
          throw TurnFailedException(err);
        }
        if (data['content'] != null ||
            data['thinking'] != null ||
            data['finish_reason'] != null ||
            data['stats'] != null) {
          yield StreamChunk(
            content: data['content'] as String? ?? '',
            thinking: data['thinking'] as String?,
            finishReason: data['finish_reason'] as String?,
            stats: data['stats'] is Map<String, dynamic>
                ? MessageStats.fromJson(data['stats'] as Map<String, dynamic>)
                : null,
            done: data['done'] == true,
          );
        }
        if (data['done'] == true) {
          break;
        }
      }
    } on DioException catch (e) {
      if (e.type == DioExceptionType.cancel) return;
      rethrow;
    }
  }

  // ─── CLI-backed providers (Claude Code / Codex) ────────────────────

  /// Sends chatId's own CLI-backed provider a message. No fixed receive
  /// timeout — CLI tasks can run far longer than a normal reply and are
  /// tracked server-side independent of this connection (see backend
  /// SendCLIMessageStream's doc comment).
  Stream<StreamChunk> sendCLIMessageStream(
    String chatId,
    String message, {
    CancelToken? cancelToken,
  }) async* {
    try {
      final lineStream = _sseLines(
        path: '/api/send/cli-stream',
        method: 'POST',
        jsonBody: {'chat_id': chatId, 'message': message},
        cancelToken: cancelToken,
        dioReceiveTimeout: Duration.zero,
      );

      await for (final line in lineStream) {
        if (!line.startsWith('data: ')) continue;
        Map<String, dynamic> data;
        try {
          data = json.decode(line.substring(6)) as Map<String, dynamic>;
        } catch (_) {
          continue;
        }
        final err = data['error'];
        if (err is String && err.isNotEmpty) {
          throw TurnFailedException(err);
        }
        if (data['content'] != null || data['finish_reason'] != null) {
          yield StreamChunk(
            content: data['content'] as String? ?? '',
            finishReason: data['finish_reason'] as String?,
            done: data['done'] == true,
          );
        }
        if (data['done'] == true) break;
      }
    } on DioException catch (e) {
      if (e.type == DioExceptionType.cancel) return;
      rethrow;
    }
  }

  Future<String> getChatCLIProvider(String chatId) async {
    final res = await _dio.get(
      '/api/chats/cli-provider',
      queryParameters: {'id': chatId},
    );
    return res.data['cli_provider'] as String? ?? '';
  }

  Future<void> setChatCLIProvider(String chatId, String cliProvider) async {
    await _dio.post(
      '/api/chats/cli-provider',
      data: {'id': chatId, 'cli_provider': cliProvider},
    );
  }

  Future<String> getChatCLIWorkdir(String chatId) async {
    final res = await _dio.get(
      '/api/chats/cli-workdir',
      queryParameters: {'id': chatId},
    );
    return res.data['workdir'] as String? ?? '';
  }

  Future<void> setChatCLIWorkdir(String chatId, String workdir) async {
    await _dio.post(
      '/api/chats/cli-workdir',
      data: {'id': chatId, 'workdir': workdir},
    );
  }

  /// Empty means the CLI uses its own configured default model.
  Future<String> getChatCLIModel(String chatId) async {
    final res = await _dio.get(
      '/api/chats/cli-model',
      queryParameters: {'id': chatId},
    );
    return res.data['model'] as String? ?? '';
  }

  /// model = '' clears the override, back to the CLI's own default.
  Future<void> setChatCLIModel(String chatId, String model) async {
    await _dio.post(
      '/api/chats/cli-model',
      data: {'id': chatId, 'model': model},
    );
  }

  /// Code Mode for one chat: (effective, pinned). `effective` is whether the
  /// coding preset is active; `pinned` is whether the user set it explicitly
  /// (vs. the project-chat default).
  Future<({bool enabled, bool pinned})> getChatCodeMode(String chatId) async {
    final res = await _dio.get(
      '/api/chats/code-mode',
      queryParameters: {'id': chatId},
    );
    return (
      enabled: res.data['enabled'] as bool? ?? false,
      pinned: res.data['pinned'] as bool? ?? false,
    );
  }

  /// enabled = true/false pins the choice; enabled = null clears the pin so
  /// the chat follows the project-chat default again.
  Future<void> setChatCodeMode(String chatId, bool? enabled) async {
    await _dio.post(
      '/api/chats/code-mode',
      data: {'id': chatId, 'enabled': enabled},
    );
  }

  /// Code Mode's sub-mode for one chat: (subMode, pinned). subMode is
  /// 'plan' | 'auto' | 'build'; pinned is whether the user chose it
  /// explicitly (vs. the "auto" default). Only meaningful when
  /// [getChatCodeMode]'s `enabled` is true.
  Future<({String subMode, bool pinned})> getChatCodeSubMode(
    String chatId,
  ) async {
    final res = await _dio.get(
      '/api/chats/code-submode',
      queryParameters: {'id': chatId},
    );
    return (
      subMode: res.data['sub_mode'] as String? ?? 'auto',
      pinned: res.data['pinned'] as bool? ?? false,
    );
  }

  /// subMode = 'plan'/'auto'/'build' pins the choice; null (or '') clears
  /// the pin so the chat follows the default ('auto') again.
  Future<void> setChatCodeSubMode(String chatId, String? subMode) async {
    await _dio.post(
      '/api/chats/code-submode',
      data: {'id': chatId, 'sub_mode': subMode},
    );
  }

  /// Model ids a CLI-backed chat can be switched to. Empty means no override
  /// list is available right now (e.g. Codex before its own model cache
  /// exists) — the CLI's own default is the only option.
  Future<List<String>> getCLIModelOptions(String cliType) async {
    final res = await _dio.get(
      '/api/cli/model-options',
      queryParameters: {'type': cliType},
    );
    final models = res.data['models'];
    return models is List ? models.cast<String>() : const [];
  }

  /// {installed, path, version, binary_name} for a CLI provider type.
  Future<Map<String, dynamic>> getCLIStatus(String cliType) async {
    final res = await _dio.get(
      '/api/cli/status',
      queryParameters: {'type': cliType},
    );
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Files under root whose path contains query — backs the "@" mention
  /// dropdown in chat_input.dart.
  Future<List<String>> listProjectFiles(String root, String query) async {
    final res = await _dio.get(
      '/api/files/mentions',
      queryParameters: {'root': root, 'query': query},
    );
    final files = res.data['files'];
    return files is List ? files.cast<String>() : const [];
  }

  /// Lists path's immediate children on the *backend's* own filesystem —
  /// path="" starts at the server's home directory. This is deliberately
  /// separate from any native OS file picker: a native picker only ever
  /// sees the connecting client's own disk, which is wrong the moment the
  /// backend is a remote self-hosted server rather than this same
  /// machine (see ServerFileBrowserDialog's doc comment for the full
  /// story). Every "pick a folder/file" control in this app should use
  /// that dialog, not FilePicker.platform, so it always resolves against
  /// whichever backend is actually connected.
  Future<ServerBrowseResult> browseServer(String path) async {
    final res = await _dio.get(
      '/api/files/browse',
      queryParameters: {'path': path},
    );
    return ServerBrowseResult.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Creates one new folder called [name] inside [parent] on the backend's
  /// disk and returns it (empty), so the folder picker can step into it.
  /// The backend refuses names that are not a single path element and
  /// names that already exist; its message comes back as the error.
  Future<ServerBrowseResult> makeServerDirectory(
    String parent,
    String name,
  ) async {
    final res = await _dio.post(
      '/api/files/mkdir',
      data: {'parent': parent, 'name': name},
    );
    return ServerBrowseResult.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Slash commands a CLI-backed chat can run — the CLI's own custom
  /// commands/prompts/skills plus its useful built-ins. Backend-sourced
  /// because these live on disk (.claude/commands, .codex/prompts) and the
  /// frontend has no filesystem access of its own.
  Future<List<CLICommand>> listCLICommands(
    String cliType,
    String chatId,
  ) async {
    final res = await _dio.get(
      '/api/cli/commands',
      queryParameters: {'type': cliType, 'chat_id': chatId},
    );
    final list = res.data['commands'];
    if (list is! List) return const [];
    return list.whereType<Map>().map(CLICommand.fromJson).toList();
  }

  /// Chat ids with a CLI stream currently running in the background.
  Future<List<String>> getRunningCLIChats() async {
    final res = await _dio.get('/api/cli/running');
    final ids = res.data['chat_ids'];
    return ids is List ? ids.cast<String>() : const [];
  }

  /// Chat ids with an ordinary (non-CLI) stream currently in flight —
  /// polled for the chat sidebar's "still working" indicator on any chat
  /// generating right now, whether that's a Self-Driving task worker, a
  /// WhatsApp/Telegram bridge reply, or another browser tab/window. Same
  /// shape as [getRunningCLIChats].
  Future<List<String>> getStreamingChats() async {
    final res = await _dio.get('/api/chats/streaming');
    final ids = res.data['chat_ids'];
    return ids is List ? ids.cast<String>() : const [];
  }

  /// Ends whatever is running in [chatId]: an answer, an agent, a message that
  /// still waits in line, a Claude Code / Codex job. Closing a stream does not.
  /// False when nothing was running.
  Future<bool> stopChat(String chatId) async {
    final res = await _dio.post('/api/chats/stop', data: {'chat_id': chatId});
    final data = res.data;
    return data is Map && data['stopped'] == true;
  }

  /// Whether [chatId] is working on an answer, and what it is waiting for.
  Future<ChatTurnState> getChatTurn(String chatId) async {
    final res = await _dio.get(
      '/api/chats/turn',
      queryParameters: {'chat_id': chatId},
    );
    return ChatTurnState.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Get recent background events (chat:done, memory:saved, memory:error,
  /// etc.) from the backend's ring buffer — used by the bug-report tab to
  /// optionally attach the last few errors to a report.
  Future<List<Map<String, dynamic>>> getEvents() async {
    final res = await _dio.get('/api/events');
    if (res.data is List) {
      return (_guard<List>(res.data)).cast<Map<String, dynamic>>();
    }
    return [];
  }

  /// Trouble with the settings or chat files the person should know about.
  Future<List<DataNotice>> getNotices() async {
    final res = await _dio.get('/api/notices');
    final data = res.data;
    if (data is! List) return const [];
    return [
      for (final n in data)
        if (n is Map<String, dynamic>) DataNotice.fromJson(n),
    ];
  }

  Future<void> dismissNotice(String id) async {
    await _dio.post('/api/notices/dismiss', data: {'id': id});
  }

  /// Get all chats list.
  Future<List<ChatSession>> listChats() async {
    final res = await _dio.get('/api/chats');
    if (res.data is List) {
      return (_guard<List>(
        res.data,
      )).map((e) => ChatSession.fromJson(e as Map<String, dynamic>)).toList();
    }
    // Backend wraps it in an object sometimes
    if (res.data is Map && res.data['chats'] != null) {
      return (_guard<List>(
        res.data['chats'],
      )).map((e) => ChatSession.fromJson(e as Map<String, dynamic>)).toList();
    }
    return [];
  }

  /// Create new chat, returns the new chat ID. With [reuseEmpty] an untouched
  /// blank chat is reopened instead of adding a second empty one.
  Future<String> newChat({bool reuseEmpty = false}) async {
    final res = await _dio.post(
      '/api/chats/new',
      data: reuseEmpty ? {'reuse_empty': true} : null,
    );
    return res.data['id'] as String? ?? '';
  }

  /// Create an agent chat with a project directory, returns the new chat ID.
  Future<String> createAgentChat(String projectPath) async {
    final res = await _dio.post(
      '/api/agent/chat',
      data: {'project_path': projectPath},
    );
    return res.data['id'] as String? ?? '';
  }

  /// Turns an EMPTY chat into a project (agent) chat rooted at [projectPath], or
  /// back into a plain chat with an empty path. Refused (409) once the chat has
  /// messages: which kind a chat is gets decided before its first message.
  Future<void> setChatProject(String chatId, String projectPath) async {
    await _dio.post(
      '/api/chats/project',
      data: {'chat_id': chatId, 'project_path': projectPath},
    );
  }

  /// Whether [path] can be a Memo project folder, whether it already is one, and
  /// whether to offer setting it up. Writes nothing.
  Future<ProjectStatus> projectStatus(String path) async {
    final res = await _dio.post('/api/projects/status', data: {'path': path});
    return ProjectStatus.fromJson(Map<String, dynamic>.from(res.data as Map));
  }

  /// Creates the project's `.memo/` folder and starter files (never overwriting
  /// anything). Refused (403) for the home folder, Memo's own folders, a foreign
  /// `.memo`, or while the Beta feature is off.
  Future<ProjectSetupResult> setupProject(String path) async {
    final res = await _dio.post('/api/projects/setup', data: {'path': path});
    return ProjectSetupResult.fromJson(Map<String, dynamic>.from(res.data as Map));
  }

  /// Remembers "never set up Memo in this folder" ([declined] false undoes it).
  Future<void> declineProject(String path, {bool declined = true}) async {
    await _dio.post('/api/projects/decline', data: {'path': path, 'declined': declined});
  }

  /// Switch to a chat by ID.
  Future<void> switchChat(String id) async {
    await _dio.post('/api/chats/switch', data: {'id': id});
  }

  /// Delete a chat by ID. [forgetMemories] also deletes what Memo learned in
  /// it ([memoriesFromChat]).
  Future<void> deleteChat(String id, {bool forgetMemories = false}) async {
    await _dio.post(
      '/api/chats/delete',
      data: {'id': id, if (forgetMemories) 'forget_memories': true},
    );
  }

  /// What Memo keeps of a chat: facts it learned there and messages.
  Future<ChatMemories> memoriesFromChat(String chatId) async {
    final res = await _dio.get(
      '/api/memory/from-chat',
      queryParameters: {'chat_id': chatId},
    );
    return ChatMemories.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Rename a chat by ID.
  Future<void> renameChat(String id, String title) async {
    await _dio.post('/api/chats/rename', data: {'id': id, 'title': title});
  }

  /// Keep a chat at the top of the list, or let it go.
  Future<void> pinChat(String id, bool pinned) async {
    await _dio.post('/api/chats/pin', data: {'id': id, 'pinned': pinned});
  }

  /// The chats with a message that contains [query] (two letters or more).
  Future<List<ChatSearchHit>> searchChats(String query) async {
    final res = await _dio.get('/api/chats/search', queryParameters: {'q': query});
    final data = res.data;
    if (data is! List) return const [];
    return [
      for (final e in data)
        if (e is Map) ChatSearchHit.fromJson(Map<String, dynamic>.from(e)),
    ];
  }

  /// Get active chat ID.
  Future<String> getActiveChatId() async {
    final res = await _dio.get('/api/chats/active');
    return res.data['id'] as String? ?? '';
  }

  /// Get a chat's messages. [chatId] names the chat explicitly; without it
  /// the backend answers with whichever chat is globally active, which
  /// another client may have switched since this one last looked (see
  /// handleMessages in internal/webserver/server.go). A chat that no longer
  /// exists (deleted on another device) comes back as a 404.
  Future<List<ChatMessage>> getMessages({String? chatId}) async {
    final res = await _dio.get(
      '/api/messages',
      queryParameters: (chatId != null && chatId.isNotEmpty) ? {'chat_id': chatId} : null,
    );
    if (res.data is List) {
      return (_guard<List>(
        res.data,
      )).map((e) => ChatMessage.fromJson(e as Map<String, dynamic>)).toList();
    }
    return [];
  }

  /// Update a message's content by index, in [chatId] when given.
  Future<void> updateMessage(int index, String content, {String? chatId}) async {
    await _dio.post(
      '/api/messages/update',
      data: {
        'index': index,
        'content': content,
        if (chatId != null && chatId.isNotEmpty) 'chat_id': chatId,
      },
    );
  }

  /// Delete a message by index, in [chatId] when given.
  Future<void> deleteMessage(int index, {String? chatId}) async {
    await _dio.post('/api/messages/delete', data: {
      'index': index,
      if (chatId != null && chatId.isNotEmpty) 'chat_id': chatId,
    });
  }

  /// Removes the person's message at [index] of [chatId] and everything after
  /// it, so that it can be asked again. Returns the picture or document it came
  /// with (of a document: its text), or null.
  Future<RepeatAttachment?> truncateMessages(int index, {required String chatId}) async {
    final res = await _dio.post(
      '/api/messages/truncate',
      data: {'chat_id': chatId, 'index': index},
    );
    final data = res.data;
    final attachment = data is Map ? data['attachment'] : null;
    if (attachment is! Map || attachment['name'] is! String || attachment['data'] is! String) {
      return null;
    }
    return RepeatAttachment(
      name: attachment['name'] as String,
      bytes: base64Decode(attachment['data'] as String),
    );
  }

  /// The memories that went into the answer at [index] of [chatId]. Needs the
  /// memory permission.
  Future<List<AnswerMemory>> getAnswerMemories(String chatId, int index) async {
    final res = await _dio.get(
      '/api/messages/memories',
      queryParameters: {'chat_id': chatId, 'index': index},
    );
    final data = res.data;
    if (data is! List) return const [];
    return [
      for (final e in data)
        if (e is Map) AnswerMemory.fromJson(Map<String, dynamic>.from(e)),
    ];
  }

  /// Saves [text] into the memory that [chatId] reads. Returns '' when it was
  /// saved, else why not: 'memory_off' or 'no_project'.
  Future<String> rememberText(String text, {required String chatId}) async {
    final res = await _dio.post(
      '/api/memory/explicit/save',
      data: {'content': text, if (chatId.isNotEmpty) 'chat_id': chatId},
    );
    final data = res.data;
    if (data is Map && data['ok'] == false) {
      final reason = data['reason'];
      return reason is String && reason.isNotEmpty ? reason : 'memory_off';
    }
    return '';
  }

  /// Appends role/content to [chatId]'s history (without one, the active
  /// session's) and persists it — no LLM turn involved. Live Mode's transcript display is the one
  /// caller today (live_realtime_session_provider.dart): messagesProvider.
  /// addMessage() alone only updates in-memory client state, which looked
  /// permanent but vanished on a chat switch or app restart since nothing
  /// had told the backend about it — this is the real persistence half.
  Future<void> appendMessage(String role, String content, {String? chatId}) async {
    await _dio.post('/api/messages/append', data: {
      'role': role,
      'content': content,
      if (chatId != null && chatId.isNotEmpty) 'chat_id': chatId,
    });
  }

  /// Export current chat as markdown.
  Future<String> exportChat() async {
    final res = await _dio.post('/api/chat/export');
    return res.data['markdown'] as String? ?? '';
  }

  /// Generate AI title for current chat.
  Future<String> generateTitle() async {
    final res = await _dio.post('/api/chat/title');
    return res.data['title'] as String? ?? '';
  }

  // ─── OpenRouter ───────────────────────────────────────────────

  /// Save OpenRouter API key and activate provider.
  Future<Map<String, dynamic>> connectOpenRouter({
    required String apiKey,
    String model = 'openai/gpt-4o',
  }) async {
    final res = await _dio.post(
      '/api/openrouter/connect',
      data: {'api_key': apiKey, 'model': model},
    );
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Fetch available models from OpenRouter for the given API key.
  Future<Map<String, dynamic>> fetchOpenRouterModels(String apiKey) async {
    final res = await _dio.post(
      '/api/openrouter/models',
      data: {'api_key': apiKey},
    );
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Fetch available models from Kilo Code's AI Gateway — same rich
  /// (pricing/context/is_free) shape as [fetchOpenRouterModels], but the
  /// endpoint itself needs no API key (Kilo's /models catalog is public),
  /// so this takes none either.
  Future<Map<String, dynamic>> fetchKiloModels() async {
    final res = await _dio.post('/api/kilo/models');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Fetch available models from OpenCode Zen — same rich shape as
  /// [fetchKiloModels] (is_free is derived server-side from a "-free" id
  /// suffix rather than a pricing field, which this endpoint doesn't
  /// carry at all), and likewise needs no API key.
  Future<Map<String, dynamic>> fetchOpenCodeZenModels() async {
    final res = await _dio.post('/api/opencode-zen/models');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Fetch available models from Cline's own gateway — same rich shape as
  /// [fetchOpenCodeZenModels] (is_free is derived server-side from a
  /// ":free" id suffix rather than a pricing field, which this endpoint
  /// doesn't carry at all), and likewise needs no API key.
  Future<Map<String, dynamic>> fetchClineModels() async {
    final res = await _dio.post('/api/cline/models');
    return _guard<Map<String, dynamic>>(res.data);
  }

  // ─── Status ─────────────────────────────────────────────────────

  /// Check backend connection status.
  Future<Map<String, dynamic>> getStatus() async {
    final res = await _dio.get('/api/status');
    return _guard<Map<String, dynamic>>(res.data);
  }

  // ─── Incognito ──────────────────────────────────────────────────

  /// The backend's actual current incognito state — isIncognito lives only
  /// in the App struct's memory (internal/app/chat.go), with no per-client
  /// concept, so a freshly loaded/reloaded client has to ask instead of
  /// assuming "off" (see IncognitoNotifier's doc comment for why that
  /// assumption was wrong).
  Future<bool> getIncognito() async {
    final res = await _dio.get('/api/incognito');
    return _guard<Map<String, dynamic>>(res.data)['enabled'] as bool? ?? false;
  }

  Future<void> toggleIncognito(bool enabled) async {
    await _dio.post('/api/incognito', data: {'enabled': enabled});
  }

  // ─── Onboarding ─────────────────────────────────────────────────

  bool? _lastOnboardingTourSeen;
  bool? _lastOnboardingLaunchpadSeen;

  bool? get lastOnboardingTourSeen => _lastOnboardingTourSeen;
  bool? get lastOnboardingLaunchpadSeen => _lastOnboardingLaunchpadSeen;

  /// Whether the first-run wizard has been completed — a durable backend
  /// fact (see config.OnboardingConfig's doc comment), not scoped to one
  /// browser origin/device the way the old SharedPreferences-only flag was.
  Future<bool> getOnboardingComplete() async {
    final res = await _dio.get('/api/onboarding');
    final data = _guard<Map<String, dynamic>>(res.data);
    _lastOnboardingTourSeen = data['tour_seen'] as bool?;
    _lastOnboardingLaunchpadSeen = data['launchpad_seen'] as bool?;
    return data['completed'] as bool? ?? false;
  }

  Future<void> setOnboardingComplete(bool completed) async {
    await _dio.put('/api/onboarding', data: {'completed': completed});
  }

  Future<void> setOnboardingFlags({bool? tourSeen, bool? launchpadSeen}) async {
    final data = <String, dynamic>{};
    if (tourSeen != null) data['tour_seen'] = tourSeen;
    if (launchpadSeen != null) data['launchpad_seen'] = launchpadSeen;
    if (data.isEmpty) return;
    await _dio.put('/api/onboarding', data: data);
  }

  // ─── System Prompt ──────────────────────────────────────────────

  Future<String> getSystemPrompt() async {
    final res = await _dio.get('/api/system-prompt');
    return res.data['prompt'] as String? ?? '';
  }

  Future<void> setSystemPrompt(String prompt) async {
    await _dio.put('/api/system-prompt', data: {'prompt': prompt});
  }

  Future<void> resetSystemPrompt() async {
    await _dio.post('/api/system-prompt/reset');
  }

  // ─── Code Mode Sub-Mode Prompts ─────────────────────────────────

  /// subMode: 'plan' | 'auto' | 'build'.
  Future<String> getCodeSubModePrompt(String subMode) async {
    final res = await _dio.get(
      '/api/code-mode/prompt',
      queryParameters: {'sub_mode': subMode},
    );
    return res.data['prompt'] as String? ?? '';
  }

  Future<void> setCodeSubModePrompt(String subMode, String prompt) async {
    await _dio.post(
      '/api/code-mode/prompt',
      data: {'sub_mode': subMode, 'prompt': prompt},
    );
  }

  Future<void> resetCodeSubModePrompt(String subMode) async {
    await _dio.post(
      '/api/code-mode/prompt/reset',
      data: {'sub_mode': subMode},
    );
  }

  /// Persists the GUI's current display language ("tr"/"en") backend-side.
  /// The backend has no display language of its own — this exists purely so
  /// a second client with no SharedPreferences of its own (the terminal
  /// REPL, internal/replcli) can follow whatever L10n.locale the GUI is
  /// currently set to.
  Future<void> setUILanguage(String lang) async {
    await _dio.put('/api/system-prompt/ui-language', data: {'language': lang});
  }

  /// The language recorded by [setUILanguage], '' when nobody chose one yet.
  Future<String> getUILanguage() async {
    final res = await _dio.get('/api/system-prompt/ui-language');
    final data = res.data;
    final lang = data is Map ? data['language'] : null;
    return lang is String ? lang : '';
  }

  /// Whether identity/persona/mood/web-search prompt injection is disabled
  /// — only memory context (if separately enabled) still reaches the model.
  Future<bool> getMinimalMode() async {
    final res = await _dio.get('/api/system-prompt/minimal-mode');
    return res.data['enabled'] as bool? ?? false;
  }

  Future<void> setMinimalMode(bool enabled) async {
    await _dio.put(
      '/api/system-prompt/minimal-mode',
      data: {'enabled': enabled},
    );
  }

  /// Granular Minimal Mode overrides — each only has any effect while
  /// Minimal Mode itself is on. Lets a user keep one category (e.g. the
  /// persona/system prompt, or ambient proactive nudging) active without
  /// having to turn Minimal Mode off entirely and get everything back.
  Future<MinimalModeOverrides> getMinimalModeOverrides() async {
    final res = await _dio.get('/api/system-prompt/minimal-mode/overrides');
    return MinimalModeOverrides.fromJson(res.data as Map<String, dynamic>);
  }

  Future<void> setMinimalModeOverrides(MinimalModeOverrides overrides) async {
    await _dio.put(
      '/api/system-prompt/minimal-mode/overrides',
      data: overrides.toJson(),
    );
  }

  // ─── Incognito Prompt ───────────────────────────────────────────

  Future<String> getIncognitoPrompt() async {
    final res = await _dio.get('/api/incognito-prompt');
    return res.data['prompt'] as String? ?? '';
  }

  Future<void> setIncognitoPrompt(String prompt) async {
    await _dio.put('/api/incognito-prompt', data: {'prompt': prompt});
  }

  // ─── Memory ─────────────────────────────────────────────────────

  Future<void> clearAllMemory() async {
    await _dio.post('/api/memory/clear');
  }

  Future<Map<String, dynamic>> getMemorySettings() async {
    final res = await _dio.get('/api/memory/settings');
    return _guard<Map<String, dynamic>>(res.data);
  }

  Future<void> updateMemorySettings({
    required int topK,
    required double minSimilarity,
  }) async {
    await _dio.put(
      '/api/memory/settings',
      data: {'top_k': topK, 'min_similarity': minSimilarity},
    );
  }

  Future<bool> getMemoryEnabled() async {
    final res = await _dio.get('/api/memory/enabled');
    return res.data['enabled'] as bool? ?? true;
  }

  Future<void> setMemoryEnabled(bool enabled) async {
    await _dio.put('/api/memory/enabled', data: {'enabled': enabled});
  }

  Future<bool> getWhisperEnabled() async {
    final res = await _dio.get('/api/whisper/enabled');
    return res.data['enabled'] as bool? ?? false;
  }

  /// Whether an external speech-to-text provider is switched on: voice input
  /// then works without the engine on this computer.
  Future<bool> hasSpeechProvider() async {
    final res = await _dio.get('/api/whisper/enabled');
    final data = res.data;
    return data is Map && data['provider'] == true;
  }

  /// What voice input on this computer is doing: the first time it is switched
  /// on its speech model is downloaded before it is on.
  Future<VoiceInputStatus> getVoiceInputStatus() async {
    try {
      final res = await _dio.get('/api/whisper/status');
      return VoiceInputStatus.fromJson(_guard<Map<String, dynamic>>(res.data));
    } on DioException catch (e) {
      if (e.response?.statusCode != 404) rethrow;
      // A server older than this app only knows on and off.
      final enabled = await getWhisperEnabled();
      return VoiceInputStatus(state: enabled ? 'ready' : 'off', enabled: enabled);
    }
  }

  Future<void> setWhisperEnabled(bool enabled) async {
    await _dio.put('/api/whisper/enabled', data: {'enabled': enabled});
  }

  // Dream (pinned-facts periodic compression) — reads go through
  // getMemorySettings() above, dream_enabled/dream_initial_delay_minutes/
  // dream_interval_hours are just more fields on the same response.
  Future<void> setDreamSettings({
    required bool enabled,
    required int initialDelayMinutes,
    required int intervalHours,
  }) async {
    await _dio.put(
      '/api/memory/dream/settings',
      data: {
        'enabled': enabled,
        'initial_delay_minutes': initialDelayMinutes,
        'interval_hours': intervalHours,
      },
    );
  }

  Future<DreamRunResult> runDreamNow() async {
    final res = await _dio.post('/api/memory/dream/run');
    final data = _guard<Map<String, dynamic>>(res.data);
    return DreamRunResult.fromJson(data);
  }

  /// What Dream merged in the last 30 days, newest run first.
  Future<List<TidyRun>> listDreamRuns() async {
    final res = await _dio.get('/api/memory/dream/runs');
    if (res.data is! List) return const [];
    return _guard<List>(res.data)
        .whereType<Map<String, dynamic>>()
        .map(TidyRun.fromJson)
        .toList();
  }

  /// Undoes one run as a whole. Returns how many memories came back.
  Future<int> undoDreamRun(String id) async {
    final res = await _dio.post('/api/memory/dream/undo', data: {'id': id});
    final data = _guard<Map<String, dynamic>>(res.data);
    return (data['restored'] as num?)?.toInt() ?? 0;
  }

  Future<List<MemorySearchResult>> debugMemorySearch(String query) async {
    final res = await _dio.get(
      '/api/memory/debug-search',
      queryParameters: {'q': query},
    );
    if (res.data is List) {
      return (_guard<List>(res.data))
          .map((e) => MemorySearchResult.fromJson(e as Map<String, dynamic>))
          .toList();
    }
    return [];
  }

  /// Every currently pinned fact about the user, for the Settings > Memory
  /// tab's read-only "what Memo knows about you" view — same JSON shape as
  /// [debugMemorySearch]'s results, unconditional (no query). Purely for
  /// the user's own inspection; nothing here feeds back into any prompt.
  Future<List<MemorySearchResult>> getKnownFacts() async {
    final res = await _dio.get('/api/memory/known-facts');
    if (res.data is List) {
      return (_guard<List>(res.data))
          .map((e) => MemorySearchResult.fromJson(e as Map<String, dynamic>))
          .toList();
    }
    return [];
  }

  /// Checkbox-based bulk delete — exact uuids only (see the backend's
  /// Store.DeleteByUUIDs doc comment for why this, not a pattern, is what
  /// the Settings > Memory tab's selection UI is built on). Returns how
  /// many rows were actually removed (a stale/already-gone id is silently
  /// skipped, not an error).
  Future<int> deleteMemoriesByIds(List<String> ids) async {
    final res = await _dio.post(
      '/api/memory/delete-by-ids',
      data: {'ids': ids},
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return (data['deleted'] as num?)?.toInt() ?? 0;
  }

  /// The memories deleted, replaced or tidied up in the last 30 days.
  Future<DeletedMemoriesPage> listDeletedMemories({
    int limit = 50,
    int offset = 0,
  }) async {
    final res = await _dio.get(
      '/api/memory/deleted',
      queryParameters: {'limit': limit, 'offset': offset},
    );
    return DeletedMemoriesPage.fromJson(
      _guard<Map<String, dynamic>>(res.data),
    );
  }

  /// Brings deleted memories back. Returns how many came back.
  Future<int> restoreMemories(List<String> ids) async {
    final res = await _dio.post(
      '/api/memory/deleted/restore',
      data: {'ids': ids},
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return (data['restored'] as num?)?.toInt() ?? 0;
  }

  /// Removes already deleted memories for good.
  Future<int> purgeDeletedMemories(List<String> ids) async {
    final res = await _dio.post(
      '/api/memory/deleted/purge',
      data: {'ids': ids},
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return (data['purged'] as num?)?.toInt() ?? 0;
  }

  /// A page of conversation-history (non-pinned) memories, for the
  /// Settings > Memory tab's browsable list.
  Future<ConversationMemoriesPage> listConversationMemories({
    int limit = 50,
    int offset = 0,
  }) async {
    final res = await _dio.get(
      '/api/memory/conversation',
      queryParameters: {'limit': limit, 'offset': offset},
    );
    return ConversationMemoriesPage.fromJson(
      _guard<Map<String, dynamic>>(res.data),
    );
  }

  /// Rewrites a pinned fact's content in place — the Settings > Memory
  /// tab's inline edit. [id] must be the fact's own uuid (from
  /// [getKnownFacts]).
  Future<void> updatePinnedFact(
    String id,
    String content, {
    String tags = '',
  }) async {
    await _dio.post(
      '/api/memory/pinned/update',
      data: {'id': id, 'content': content, 'tags': tags},
    );
  }

  Future<void> saveExplicitMemory(String content, {String tags = ''}) async {
    await _dio.post(
      '/api/memory/explicit/save',
      data: {'content': content, 'tags': tags},
    );
  }

  /// "/remember" typed in [chatId]: saved into the memory that chat reads.
  Future<RememberResult> rememberInChat(String content, String chatId) async {
    final res = await _dio.post(
      '/api/memory/explicit/save',
      data: {'content': content, 'chat_id': chatId},
    );
    return RememberResult.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// The facts Memo learned by itself, newest first.
  Future<List<MemorySearchResult>> listLearnedFacts({int limit = 20}) async {
    final res = await _dio.get(
      '/api/memory/learned',
      queryParameters: {'limit': limit},
    );
    if (res.data is! List) return const [];
    return _guard<List>(res.data)
        .whereType<Map<String, dynamic>>()
        .map(MemorySearchResult.fromJson)
        .toList();
  }

  /// Takes back a fact Memo learned by itself; the fact it had replaced comes
  /// back. False when it is gone already.
  Future<bool> undoLearnedFact(String id) async {
    final res = await _dio.post('/api/memory/learned/undo', data: {'id': id});
    final data = _guard<Map<String, dynamic>>(res.data);
    return data['undone'] == true;
  }

  /// Switches learning facts from conversations on or off.
  Future<void> setFactLearning(bool on) async {
    await _dio.put(
      '/api/memory/settings',
      data: {'auto_fact_extraction': on},
    );
  }

  /// Deletes the kept conversations; the saved facts stay. Can be restored,
  /// unlike [clearAllMemory].
  Future<void> clearMemoryHistory() async {
    await _dio.post('/api/memory/clear', data: {'only': 'history'});
  }

  /// What "/forget [words]" would delete: the saved facts that contain every
  /// word, or old chat messages with [chats]. Deletes nothing.
  Future<ConversationMemoriesPage> searchMemoriesToForget(
    String words, {
    String? chatId,
    bool chats = false,
    int limit = 100,
  }) async {
    final res = await _dio.get(
      '/api/memory/forget/search',
      queryParameters: {
        'q': words,
        if (chatId != null && chatId.isNotEmpty) 'chat_id': chatId,
        if (chats) 'chats': '1',
        'limit': limit,
      },
    );
    return ConversationMemoriesPage.fromJson(
      _guard<Map<String, dynamic>>(res.data),
    );
  }

  /// Every memory as one JSON file.
  Future<List<int>> exportMemories() async {
    final res = await _dio.get(
      '/api/memory/export',
      options: Options(responseType: ResponseType.bytes),
    );
    return _guard<List<int>>(res.data);
  }

  /// Adds the memories of a file [exportMemories] wrote.
  Future<MemoryImportResult> importMemories(String jsonData) async {
    final res = await _dio.post(
      '/api/memory/import',
      data: jsonData,
      options: Options(headers: {'Content-Type': 'application/json'}),
    );
    return MemoryImportResult.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<MemoryStats> getMemoryStats() async {
    final res = await _dio.get('/api/memory/stats');
    return MemoryStats.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<UsageStatsSummary> getUsageStats({int days = 30}) async {
    final res = await _dio.get(
      '/api/stats/usage',
      queryParameters: {'days': days},
    );
    return UsageStatsSummary.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<DevGatewayConfig> getDevGatewayConfig() async {
    final res = await _dio.get('/api/dev-gateway/config');
    return DevGatewayConfig.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<void> setDevGatewayConfig({
    required bool requireAPIKey,
    required bool useMemory,
    required String systemPrompt,
  }) async {
    await _dio.put(
      '/api/dev-gateway/config',
      data: {
        'require_api_key': requireAPIKey,
        'use_memory': useMemory,
        'system_prompt': systemPrompt,
      },
    );
  }

  // ── MCP server (Developer › Connect your agents) ────────────────────────

  Future<McpStatus> getMcpStatus() async {
    final res = await _dio.get('/api/mcp/config');
    return McpStatus.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<void> setMcpEnabled(bool enabled) async {
    await _dio.put('/api/mcp/config', data: {'enabled': enabled});
  }

  /// Creates a client; the returned token is shown once and never again.
  Future<McpCreatedClient> createMcpClient({
    required String name,
    required List<String> groups,
    required String memoryScope,
  }) async {
    final res = await _dio.post(
      '/api/mcp/clients',
      data: {'name': name, 'groups': groups, 'memory_scope': memoryScope},
    );
    return McpCreatedClient.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Changes what a client may do; its token stays the same.
  Future<void> updateMcpClient(String id, {required List<String> groups, required String memoryScope}) async {
    await _dio.patch(
      '/api/mcp/clients/${Uri.encodeComponent(id)}',
      data: {'groups': groups, 'memory_scope': memoryScope},
    );
  }

  Future<void> deleteMcpClient(String id) async {
    await _dio.delete('/api/mcp/clients/${Uri.encodeComponent(id)}');
  }

  /// The coding agents on the computer Memo runs on.
  Future<McpAgents> getMcpAgents() async {
    final res = await _dio.get('/api/mcp/agents');
    return McpAgents.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Connects an agent, or repairs its connection, and turns the MCP server
  /// on. Runs the agent's own command, which can take a while.
  Future<McpConnected> connectMcpAgent(String agent) async {
    final res = await _dio.post('/api/mcp/agents/${Uri.encodeComponent(agent)}');
    return McpConnected.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<void> disconnectMcpAgent(String agent) async {
    await _dio.delete('/api/mcp/agents/${Uri.encodeComponent(agent)}');
  }

  /// Memory notes: the folders holding Memo's important memory as
  /// Markdown (general + one per Memo project).
  Future<List<Map<String, dynamic>>> getMemoryNotesPools() async {
    final res = await _dio.get('/api/memory/notes');
    final list = _guard<Map<String, dynamic>>(res.data)['pools'];
    if (list is! List) return const [];
    return list.whereType<Map<String, dynamic>>().toList();
  }

  /// Syncs the notes and the memory now; returns the counts.
  Future<Map<String, dynamic>> syncMemoryNotes() async {
    final res = await _dio.post('/api/memory/notes/sync', data: {});
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Shows the note folders inside an Obsidian vault (links, no copies).
  Future<List<Map<String, dynamic>>> linkMemoryNotesVault(String vault) async {
    final res = await _dio.post('/api/memory/notes/vault', data: {'vault': vault});
    final list = _guard<Map<String, dynamic>>(res.data)['links'];
    if (list is! List) return const [];
    return list.whereType<Map<String, dynamic>>().toList();
  }

  /// MCP calls (actions group) waiting for the user's answer.
  Future<List<McpApproval>> getMcpApprovals() async {
    final res = await _dio.get('/api/mcp/approvals');
    final list = _guard<Map<String, dynamic>>(res.data)['approvals'];
    if (list is! List) return const [];
    return list.map((e) => McpApproval.fromJson(e as Map<String, dynamic>)).toList();
  }

  Future<void> resolveMcpApproval(String id, {required bool approve}) async {
    await _dio.post('/api/mcp/approvals/${Uri.encodeComponent(id)}', data: {'approve': approve});
  }

  /// Generates a fresh dev-gateway API key, invalidating the previous one
  /// immediately, and returns it.
  Future<String> rotateDevGatewayToken() async {
    final res = await _dio.post('/api/dev-gateway/token/rotate');
    return _guard<Map<String, dynamic>>(res.data)['token'] as String? ?? '';
  }

  Future<ClaudeCodeCLIState> getClaudeCodeCLIState() async {
    final res = await _dio.get('/api/dev-gateway/claude-code-cli');
    final data = _guard<Map<String, dynamic>>(res.data);
    return ClaudeCodeCLIState.fromJson(data);
  }

  Future<ClaudeCodeCLIState> setClaudeCodeCLIConnected({
    required bool connect,
    required String baseUrl,
    String model = '',
  }) async {
    final res = await _dio.post(
      '/api/dev-gateway/claude-code-cli',
      data: {'connect': connect, 'base_url': baseUrl, 'model': model},
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return ClaudeCodeCLIState.fromJson(data);
  }

  Future<List<GatewayModel>> getGatewayModels() async {
    final res = await _dio.get('/api/dev-gateway/models');
    final list = res.data;
    if (list is! List) return [];
    return list
        .map((e) => GatewayModel.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  Future<List<GatewayLogEntry>> getGatewayLogs() async {
    final res = await _dio.get('/api/dev-gateway/logs');
    final list = res.data;
    if (list is! List) return [];
    return list
        .map((e) => GatewayLogEntry.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// Synthesizes a short "what did you notice about yourself" reflection
  /// from the user's own conversation memory + mood trend over the last
  /// [windowDays] days (0 = backend default). [lang] is the UI locale
  /// ("tr"/"en"), same convention routines already use.
  Future<String> generateSelfInsight({
    int windowDays = 0,
    String lang = 'tr',
  }) async {
    final res = await _dio.post(
      '/api/memory/insight',
      data: {'window_days': windowDays, 'lang': lang},
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return (data['insight'] as String?) ?? '';
  }

  Future<List<MemorySearchResult>> filteredMemorySearch(
    String query, {
    String? since,
    String? tag,
  }) async {
    final params = <String, dynamic>{'q': query};
    if (since != null) params['since'] = since;
    if (tag != null && tag.isNotEmpty) params['tag'] = tag;
    final res = await _dio.get('/api/memory/search', queryParameters: params);
    if (res.data is List) {
      return (_guard<List>(res.data))
          .map((e) => MemorySearchResult.fromJson(e as Map<String, dynamic>))
          .toList();
    }
    return [];
  }

  /// Sends free-form text (typically another AI's answer describing what it
  /// knows about the user) to be structured by the active model into atomic
  /// memory facts (+ an optional learned communication-style summary) and
  /// saved. Returns `{'factsSaved': int, 'styleUpdated': bool}`.
  Future<Map<String, dynamic>> importMemoryFromText(String content) async {
    final res = await _dio.post(
      '/api/memory/import-text',
      data: {'content': content},
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return {
      'factsSaved': (data['facts_saved'] as int?) ?? 0,
      'styleUpdated': (data['style_updated'] as bool?) ?? false,
    };
  }

  // ─── Models (Local) ─────────────────────────────────────────────

  Future<List<LocalModel>> listLocalModels() async {
    final res = await _dio.get('/api/models/local');
    if (res.data is List) {
      return (_guard<List>(
        res.data,
      )).map((e) => LocalModel.fromJson(e as Map<String, dynamic>)).toList();
    }
    return [];
  }

  Future<void> deleteLocalModel(String path) async {
    await _dio.delete('/api/models/local', data: {'path': path});
  }

  Future<void> importModel(String path) async {
    await _dio.post('/api/models/import', data: {'path': path});
  }

  /// Starts [path] in place of the running chat model. [ctxSize] 0 keeps what
  /// was chosen for this model before, -1 goes back to automatic.
  Future<void> startModel({
    required String path,
    int ctxSize = 0,
    int gpuLayers = -1,
  }) async {
    try {
      await _dio.post(
        '/api/models/start',
        data: {
          'path': path,
          'ctx_size': ctxSize,
          'gpu_layers': gpuLayers,
        },
        // The backend blocks this whole request until llama-server reports
        // ready (StartLocalModel's WaitReady budget is 180s — a large model
        // on a slow disk can genuinely take close to that on its first,
        // OS-file-cache-cold load — and the same again when the graphics card
        // refuses the model and it is loaded on the CPU). The default 120s
        // receiveTimeout would fire first and throw a "failed to start"
        // DioException while the backend is still successfully loading it in
        // the background — override with margin above the backend's own budget.
        options: Options(receiveTimeout: const Duration(seconds: 390)),
      );
    } on DioException catch (e) {
      throw _wordedException(e) ?? Exception(_extractErrorMessage(e));
    }
  }

  /// The backend's own sentence for the person, null when [e] carries none.
  WordedException? _wordedException(DioException e) {
    final code = e.response?.headers.value(wordedErrorHeader) ?? '';
    if (code.isEmpty) return null;
    return WordedException(_extractErrorMessage(e).trim(), code: code);
  }

  String _extractErrorMessage(DioException e) {
    if (e.response?.data != null) {
      // If server returned a plain string error or a JSON with error field
      if (e.response?.data is String) return e.response!.data as String;
      if (e.response?.data is Map && e.response?.data['error'] != null) {
        return e.response?.data['error'].toString() ??
            e.message ??
            'Unknown error';
      }
    }
    return e.message ?? 'Unknown error';
  }

  Future<void> stopModel() async {
    try {
      await _dio.post('/api/models/stop');
    } on DioException catch (e) {
      throw Exception(_extractErrorMessage(e).trim());
    }
  }

  Future<ServerStatus> getModelStatus() async {
    final res = await _dio.get('/api/models/status');
    return ServerStatus.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<Map<String, dynamic>> getLlamaConfig() async {
    final res = await _dio.get('/api/models/config');
    return _guard<Map<String, dynamic>>(res.data);
  }

  Future<void> updateLlamaConfig({
    String? engineMode,
    String? binaryPath,
    int? port,
    int? ctxSize,
    double? temperature,
    double? topP,
    int? maxTokens,
    String? effortLevel,
    bool? chatAutoStart,
  }) async {
    final data = <String, dynamic>{};
    if (engineMode != null) data['engine_mode'] = engineMode;
    if (binaryPath != null) data['binary_path'] = binaryPath;
    if (port != null) data['port'] = port;
    if (ctxSize != null) data['ctx_size'] = ctxSize;
    if (temperature != null) data['temperature'] = temperature;
    if (topP != null) data['top_p'] = topP;
    if (maxTokens != null) data['max_tokens'] = maxTokens;
    if (effortLevel != null) data['effort_level'] = effortLevel;
    if (chatAutoStart != null) data['chat_auto_start'] = chatAutoStart;

    await _dio.put('/api/models/config', data: data);
  }

  // ─── Embedding Model ───────────────────────────────────────────

  Future<void> startEmbeddingModel({
    required String path,
    int gpuLayers = -1,
  }) async {
    try {
      await _dio.post(
        '/api/models/embedding/start',
        data: {'path': path, 'gpu_layers': gpuLayers},
        // StartEmbeddingModel retries up to 3 times, each with its own 120s
        // WaitReady budget (a fresh embedding server occasionally dies within
        // its first second or two, which this retry recovers from) — worst
        // case close to 6 minutes. Same reasoning as startModel above: the
        // default 120s receiveTimeout would fire well before that and report
        // a spurious failure while the backend is still retrying.
        options: Options(receiveTimeout: const Duration(minutes: 7)),
      );
    } on DioException catch (e) {
      throw Exception(_extractErrorMessage(e));
    }
  }

  Future<void> stopEmbeddingModel() async {
    await _dio.post('/api/models/embedding/stop');
  }

  Future<ServerStatus> getEmbeddingStatus() async {
    final res = await _dio.get('/api/models/embedding/status');
    return ServerStatus.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  // ─── GPU ────────────────────────────────────────────────────────

  Future<GPUInfo> getGpuInfo() async {
    final res = await _dio.get('/api/gpu');
    return GPUInfo.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  // ─── Model Store (HF) ──────────────────────────────────────────

  Future<List<HFModelResult>> searchModels(String query) async {
    final res = await _dio.post('/api/models/search', data: {'query': query});
    if (res.data is List) {
      return (_guard<List>(
        res.data,
      )).map((e) => HFModelResult.fromJson(e as Map<String, dynamic>)).toList();
    }
    return [];
  }

  Future<List<GGUFFile>> getModelFiles(String repoId) async {
    final res = await _dio.get(
      '/api/models/files',
      queryParameters: {'repo': repoId},
    );
    if (res.data is List) {
      return (_guard<List>(
        res.data,
      )).map((e) => GGUFFile.fromJson(e as Map<String, dynamic>)).toList();
    }
    return [];
  }

  Future<void> downloadModel(
    String repoId,
    String filename, {
    int expectedSize = 0,
  }) async {
    await _dio.post(
      '/api/models/download',
      data: {
        'repo_id': repoId,
        'filename': filename,
        'expected_size': expectedSize,
      },
    );
  }

  Future<List<DownloadProgress>> getDownloadProgress() async {
    final res = await _dio.get('/api/models/download/progress');
    if (res.data is List) {
      return (_guard<List>(res.data))
          .map((e) => DownloadProgress.fromJson(e as Map<String, dynamic>))
          .toList();
    }
    return [];
  }

  Future<void> cancelDownload(String repoId, String filename) async {
    await _dio.post(
      '/api/models/download/cancel',
      data: {'repo_id': repoId, 'filename': filename},
    );
  }

  // ─── Llama Installation ─────────────────────────────────────────

  Future<bool> checkLlamaInstallation() async {
    final res = await _dio.get('/api/models/llama/check');
    return res.data['installed'] as bool? ?? false;
  }

  /// Starts installing the engine; [getEngineInstallStatus] tells how it goes.
  Future<void> installLlamaServer() async {
    await _dio.post('/api/models/llama/install');
  }

  Future<EngineInstallStatus> getEngineInstallStatus() async {
    final res = await _dio.get('/api/models/llama/install/status');
    return EngineInstallStatus.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<void> skipLlamaGPUInstall() async {
    await _dio.post('/api/models/llama/skip');
  }

  // ─── Remote Access ──────────────────────────────────────────────

  Future<Map<String, dynamic>> getRemoteAccess() async {
    final res = await _dio.get('/api/remote-access');
    _applyRemoteToken(res.data);
    return _guard<Map<String, dynamic>>(res.data);
  }

  Future<void> setRemoteAccess(
    bool enabled,
    int port, {
    bool ngrokMode = false,
    String ngrokToken = '',
  }) async {
    final res = await _dio.put(
      '/api/remote-access',
      data: {
        'enabled': enabled,
        'port': port,
        'ngrok_mode': ngrokMode,
        'ngrok_token': ngrokToken,
      },
    );
    // This request may have just switched the server from 127.0.0.1
    // (unauthenticated) to 0.0.0.0 (token-gated) — it's sent while the
    // listener is still the old, unauthenticated one, so it's the one
    // chance to learn the token before every later request needs it.
    _applyRemoteToken(res.data);
  }

  Future<void> setRemoteAccessAutoStart(bool autoStart) async {
    final res = await _dio.put(
      '/api/remote-access',
      data: {'ngrok_auto_start': autoStart},
    );
    _applyRemoteToken(res.data);
  }

  // ─── Web chat (ChatGPT / claude.ai through a browser window, Beta) ───

  /// Per-site state: {beta, notice_version, sites:[{site, name, running,
  /// state, verified, installed, connecting, error?, consented}]}.
  Future<Map<String, dynamic>> getWebChat() async {
    final res = await _dio.get('/api/webchat');
    final data = _guard<Map>(res.data);
    return Map<String, dynamic>.from(data);
  }

  /// [action]: consent | revoke | connect | disconnect. Returns the new state.
  Future<Map<String, dynamic>> webChatAction(
    String action,
    String site, {
    bool forget = false,
  }) async {
    final res = await _dio.post(
      '/api/webchat',
      data: {'action': action, 'site': site, if (forget) 'forget': true},
    );
    final data = _guard<Map>(res.data);
    return Map<String, dynamic>.from(data);
  }

  /// Toggles experimental (beta) features.
  Future<void> setBeta(bool enabled) async {
    await _dio.put('/api/remote-access', data: {'beta': enabled});
  }

  /// Updates the remote-access auth mode (Faz 2, yapacam.md):
  /// "none"/"token"/"password"/"token_password". [password] may be left
  /// empty when re-saving mode/username without changing an existing
  /// password — the backend keeps the current hash in that case.
  Future<void> setRemoteAuthConfig(
    String mode, {
    String username = '',
    String password = '',
  }) async {
    final res = await _dio.put(
      '/api/remote-access',
      data: {'auth_mode': mode, 'username': username, 'password': password},
    );
    _applyRemoteToken(res.data);
  }

  /// Logs in with username/password (only valid in "password"/
  /// "token_password" modes) and returns the session token on success —
  /// the caller is responsible for applying it the same way a device
  /// token is applied (see savedRemoteToken/onRemoteTokenLearned).
  /// Throws a [DioException] with status 429 on brute-force lockout
  /// (a Retry-After header is included) or 401 on bad credentials.
  Future<String> loginRemote(String username, String password, {bool remember = false}) async {
    return (await login(username, password, remember: remember)).sessionToken;
  }

  /// Lists every paired device (never includes the token itself — only
  /// shown once, at creation, by [createRemoteDevice]).
  Future<List<Map<String, dynamic>>> listRemoteDevices() async {
    final res = await _dio.get('/api/remote-access/devices');
    return List<Map<String, dynamic>>.from(res.data as List);
  }

  /// Creates a new paired device and returns its plaintext token — the
  /// only time it's ever available; only a hash is persisted afterward.
  Future<String> createRemoteDevice(String name) async {
    final res = await _dio.post(
      '/api/remote-access/devices',
      data: {'name': name},
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return data['token'] as String? ?? '';
  }

  /// Revokes a paired device's access permanently.
  Future<void> revokeRemoteDevice(String id) async {
    await _dio.delete('/api/remote-access/devices/$id');
  }

  /// Configures the embedded Tailscale tunnel (stable URL, no extra binary).
  Future<void> setTailscaleMode(
    bool enabled,
    int port, {
    String authKey = '',
    String hostname = '',
    bool funnel = false,
  }) async {
    await _dio.put(
      '/api/remote-access',
      data: {
        'enabled': enabled,
        'port': port,
        'tunnel_mode': 'tailscale',
        'tailscale_key': authKey,
        'tailscale_hostname': hostname,
        'tailscale_funnel': funnel,
      },
    );
  }

  // ─── Sync ───────────────────────────────────────────────────────

  Future<bool> checkSyncAuth() async {
    final res = await _dio.get('/api/sync/auth');
    return res.data['authenticated'] as bool? ?? false;
  }

  Future<String> startSyncAuth() async {
    final res = await _dio.post('/api/sync/auth');
    return res.data['url'] as String? ?? '';
  }

  Future<Map<String, dynamic>> getSyncAccount() async {
    final res = await _dio.get('/api/sync/account');
    return _guard<Map<String, dynamic>>(res.data);
  }

  Future<Map<String, dynamic>> getSyncSettings() async {
    final res = await _dio.get('/api/sync/settings');
    return _guard<Map<String, dynamic>>(res.data);
  }

  Future<void> updateSyncSettings({
    required bool enabled,
    required String clientId,
    required String clientSecret,
    required String passphrase,
    required String tokenPath,
    required int intervalMessages,
  }) async {
    await _dio.put(
      '/api/sync/settings',
      data: {
        'enabled': enabled,
        'client_id': clientId,
        'client_secret': clientSecret,
        'passphrase': passphrase,
        'token_path': tokenPath,
        'interval_messages': intervalMessages,
      },
    );
  }

  Future<void> triggerSync() async {
    await _dio.post('/api/sync/trigger');
  }

  /// Starts restoring the latest Drive backup in the background. The backend
  /// copies the current data first; [withoutCopy] goes on when it cannot.
  Future<void> pullSync({bool withoutCopy = false}) async {
    await _dio.post(
      '/api/sync/pull',
      queryParameters: {if (withoutCopy) 'without_copy': '1'},
    );
  }

  /// What the Drive backup does now, when it last worked and what went wrong
  /// last ({op, phase, last_backup_at, last_backup_size, last_error,
  /// last_error_code, last_error_op, last_error_at, restored_at}).
  Future<Map<String, dynamic>> getSyncStatus() async {
    final res = await _dio.get('/api/sync/status');
    return _guard<Map<String, dynamic>>(res.data);
  }

  Future<void> syncNow() async {
    await _dio.post('/api/sync/now');
  }

  Future<void> disconnectSync() async {
    await _dio.post('/api/sync/disconnect');
  }

  // ─── Backup / Restore (.memo) ────────────────────────────────────

  /// Export all user data as .memo bytes.
  Future<List<int>> exportData({
    bool includeModels = false,
    String? password,
  }) async {
    if (password != null) {
      final res = await _dio.post(
        '/api/export',
        data: {'include_models': includeModels, 'password': password},
        options: Options(responseType: ResponseType.bytes),
      );
      return _guard<List<int>>(res.data);
    }
    final res = await _dio.get(
      '/api/export',
      queryParameters: {'include_models': includeModels.toString()},
      options: Options(responseType: ResponseType.bytes),
    );
    return _guard<List<int>>(res.data);
  }

  /// Import from .memo bytes. The backend copies the current data first and
  /// refuses (code safety_copy_failed) when it cannot; [withoutCopy] goes on
  /// anyway.
  Future<void> importData(
    List<int> data, {
    String? password,
    bool withoutCopy = false,
  }) async {
    final query = {if (withoutCopy) 'without_copy': '1'};
    if (password != null) {
      await _dio.post(
        '/api/import',
        queryParameters: query,
        data: {'data': base64Encode(data), 'password': password},
        options: Options(receiveTimeout: _restoreTimeout),
      );
      return;
    }
    await _dio.post(
      '/api/import',
      queryParameters: query,
      data: Stream.fromIterable([data]),
      options: Options(
        contentType: 'application/octet-stream',
        headers: {'Content-Length': data.length.toString()},
        receiveTimeout: _restoreTimeout,
      ),
    );
  }

  /// Copying hundreds of megabytes on a slow disk outlasts the usual limit,
  /// and a restore that looks failed but goes on is worse than a long wait.
  static const _restoreTimeout = Duration(minutes: 15);

  /// The copies Memo made by itself, newest first ({name, kind, created_at,
  /// size}), and how the daily one is doing ({enabled, problem, checked_at};
  /// null on a backend that makes none).
  Future<({List<Map<String, dynamic>> copies, Map<String, dynamic>? auto})>
      getBackupCopies() async {
    final res = await _dio.get('/api/backups');
    return _backupCopies(res.data);
  }

  /// Switches the daily copy on or off; answers like [getBackupCopies].
  Future<({List<Map<String, dynamic>> copies, Map<String, dynamic>? auto})>
      setAutoBackup(bool enabled) async {
    final res = await _dio.put('/api/backups', data: {'auto': enabled});
    return _backupCopies(res.data);
  }

  static ({List<Map<String, dynamic>> copies, Map<String, dynamic>? auto})
      _backupCopies(Object? data) {
    final list = data is Map ? data['backups'] : null;
    final auto = data is Map ? data['auto'] : null;
    return (
      copies: [
        if (list is List)
          for (final e in list)
            if (e is Map) Map<String, dynamic>.from(e),
      ],
      auto: auto is Map ? Map<String, dynamic>.from(auto) : null,
    );
  }

  /// Puts one of those copies back.
  Future<void> restoreBackupCopy(String name, {bool withoutCopy = false}) async {
    await _dio.post(
      '/api/backups/restore',
      data: {'name': name, 'without_copy': withoutCopy},
      options: Options(receiveTimeout: _restoreTimeout),
    );
  }

  /// Wipe all user data.
  Future<void> wipeData() async {
    await _dio.post('/api/wipe');
  }

  /// Remove the terminal `memo` CLI entry points, leaving config/data intact.
  Future<void> removeCli() async {
    await _dio.post('/api/cli/remove');
  }

  /// Re-copy the currently running binary onto the CLI's install location
  /// and rewrite its PATH wrapper. Fixes a stale/broken `memo` command.
  Future<void> reinstallCli() async {
    await _dio.post('/api/cli/reinstall');
  }

  /// Fully remove Memo: CLI entry points plus everything under the data
  /// directory (config, sessions, engine binaries), optionally preserving
  /// the memory database. Resolves to the folder the memory was saved in,
  /// null when there was nothing to save; throws, with nothing deleted, when
  /// the memory could not be saved.
  Future<String?> uninstallMemo({required bool keepMemory}) async {
    final res = await _dio.post('/api/uninstall', data: {'keep_memory': keepMemory});
    final data = res.data;
    final backup = data is Map ? data['memory_backup'] : null;
    return backup is String && backup.isNotEmpty ? backup : null;
  }

  // ─── Transcription ───────────────────────────────────────────────

  Future<String> transcribeAudio(Uint8List audioData) async {
    try {
      final res = await _dio.post(
        '/api/transcribe',
        data: audioData,
        options: Options(contentType: 'application/octet-stream'),
      );
      return res.data['text'] as String? ?? '';
    } on DioException catch (e) {
      final worded = _wordedException(e);
      if (worded == null) rethrow;
      throw worded;
    }
  }

  // ─── TTS (Voice Live Mode, Faz 1 — see docs/plans/PLAN_voice_live_mode_faz1.md) ──

  /// Synthesizes [text] to WAV-encoded audio bytes via the backend's Piper
  /// synthesizer (POST /api/tts/synthesize). Mirrors transcribeAudio's shape
  /// in reverse: raw bytes response instead of raw bytes request, since the
  /// backend replies with `Content-Type: audio/wav` directly rather than
  /// base64-in-JSON — see internal/webserver's handleTTSSynthesize doc.
  Future<Uint8List> synthesizeSpeech(String text) async {
    final res = await _dio.post(
      '/api/tts/synthesize',
      data: {'text': text},
      options: Options(responseType: ResponseType.bytes),
    );
    return Uint8List.fromList(_guard<List<int>>(res.data));
  }

  /// Fetches one cached local "thinking" filler sound (GET
  /// /api/tts/filler, Faz 3) — same raw-bytes response shape as
  /// [synthesizeSpeech], no request body since there's nothing to
  /// configure.
  Future<Uint8List> getTTSFiller() async {
    final res = await _dio.get(
      '/api/tts/filler',
      options: Options(responseType: ResponseType.bytes),
    );
    return Uint8List.fromList(_guard<List<int>>(res.data));
  }

  // ─── Image ──────────────────────────────────────────────────────

  /// A chat image as a `data:` URI, read by the backend from its own disk —
  /// see ChatImage for why clients must not read the path themselves.
  Future<String> getImageBase64(String path) async {
    final res = await _dio.get('/api/image', queryParameters: {'path': path});
    final data = res.data;
    if (data is Map && data['data'] is String) return data['data'] as String;
    return '';
  }

  // ─── File Upload ────────────────────────────────────────────────

  /// Send a file (image or document) with SSE streaming. Exactly one of
  /// [filePath] (desktop's real filesystem path) or [fileBytes] (web, which has
  /// no filesystem to point a path at — see chat_input.dart's picker handlers)
  /// is expected to be non-null. [chatId] as in [sendMessageStream].
  Stream<StreamChunk> sendFileStream(
    String message, {
    String? filePath,
    Uint8List? fileBytes,
    String? fileName,
    String? chatId,
    CancelToken? cancelToken,
  }) async* {
    try {
      final formData = FormData.fromMap({
        'message': message,
        if (chatId != null && chatId.isNotEmpty) 'chat_id': chatId,
        'file': filePath != null
            ? await MultipartFile.fromFile(filePath, filename: fileName)
            : MultipartFile.fromBytes(fileBytes!, filename: fileName),
      });
      final lineStream = _sseLines(
        path: '/api/send_file/stream',
        method: 'POST',
        form: formData,
        cancelToken: cancelToken,
      );

      await for (final line in lineStream) {
        if (!line.startsWith('data: ')) continue;
        final jsonStr = line.substring(6);

        // Decode in its own guard: only genuine JSON parse failures should be
        // skipped here. A backend error field must NOT be swallowed — that was
        // the bug where a failed Orchestra/agent run silently committed only its
        // "Şef planlıyor..." preamble and looked frozen.
        Map<String, dynamic> data;
        try {
          data = json.decode(jsonStr) as Map<String, dynamic>;
        } catch (_) {
          continue; // malformed chunk — skip
        }

        final err = data['error'];
        if (err is String && err.isNotEmpty) {
          throw TurnFailedException(err);
        }
        if (data['content'] != null ||
            data['thinking'] != null ||
            data['finish_reason'] != null ||
            data['stats'] != null) {
          yield StreamChunk(
            content: data['content'] as String? ?? '',
            thinking: data['thinking'] as String?,
            finishReason: data['finish_reason'] as String?,
            stats: data['stats'] is Map<String, dynamic>
                ? MessageStats.fromJson(data['stats'] as Map<String, dynamic>)
                : null,
            done: data['done'] == true,
          );
        }
        if (data['done'] == true) {
          break;
        }
      }
    } on DioException catch (e) {
      if (e.type == DioExceptionType.cancel) return;
      rethrow;
    }
  }

  // ─── Auth gate (setup / login) ─────────────────────────────────

  /// Fetches whether a first-run setup is still pending and the current
  /// auth mode. Unauthenticated route (see backend isSetupBootstrapPath).
  Future<SetupStatus> fetchSetupStatus() async {
    final res = await _dio.get('/api/setup/status');
    return SetupStatus.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Applies the session token from a password login the same way a device
  /// token is applied (see _applyRemoteToken).
  void setSessionToken(String token) {
    _dio.options.headers['X-Memo-Token'] = token;
    onRemoteTokenLearned?.call(token);
  }

  /// Forgets the credential this client is sending, without persisting
  /// anything — the live counterpart to clearServerCoupledState's
  /// SharedPreferences cleanup, which alone would leave a dead token in
  /// this already-constructed client's headers until the next login.
  /// Deliberately does not fire onRemoteTokenLearned: that callback's job
  /// is to save a token, and there is nothing here to save.
  void clearSessionToken() {
    _dio.options.headers.remove('X-Memo-Token');
  }

  /// Version probe that distinguishes "unauthorized" (401 — backend is up,
  /// this client lacks a valid credential) from "down" (no reachable
  /// backend). Only 401 denotes an auth problem; every other failure is
  /// treated as unreachable so the app can show its normal connection error.
  Future<ApiAuthStatus> probeAuth() async {
    try {
      await _dio.get('/api/version');
      return ApiAuthStatus.ok;
    } on DioException catch (e) {
      if (e.response?.statusCode == 401) return ApiAuthStatus.unauthorized;
      return ApiAuthStatus.down;
    } catch (_) {
      return ApiAuthStatus.down;
    }
  }

  /// Creates the very first admin account (only valid while the backend
  /// reports needs_setup) and returns the issued session token.
  ///
  /// [setupCode] proves access to the server's screen or log; a client on
  /// another device needs it (see [SetupStatus.setupCodeRequired]).
  Future<String> setupCreateAdmin(
    String username,
    String password, {
    String setupCode = '',
  }) async {
    final res = await _dio.post(
      '/api/setup/create-admin',
      data: {
        'username': username,
        'password': password,
        if (setupCode.isNotEmpty) 'setup_code': setupCode,
      },
    );
    return _guard<Map<String, dynamic>>(res.data)['session_token'] as String? ?? '';
  }

  /// Creates the first device token for the token-only first-run setup
  /// choice (only valid while the backend reports needs_setup) — the
  /// unauthenticated counterpart to [createRemoteDevice], which requires a
  /// credential this client doesn't have yet at this point in setup. Sets
  /// the backend's auth mode to "token" as part of the same call.
  Future<String> setupCreateDevice(String name, {String setupCode = ''}) async {
    final res = await _dio.post(
      '/api/setup/create-device',
      data: {
        'name': name,
        if (setupCode.isNotEmpty) 'setup_code': setupCode,
      },
    );
    return _guard<Map<String, dynamic>>(res.data)['token'] as String? ?? '';
  }

  /// Marks the first-run remote-access prompt as declined ("this device only")
  /// on a loopback backend so NeedsSetup stays false across restarts/origins.
  Future<void> setupDecline() async {
    await _dio.post('/api/setup/decline');
  }

  /// Password login; returns the session token and the account's role.
  /// [remember] requests the longer "remember me" session lifetime
  /// (backend: remoteauth.RememberSessionTTL) instead of the default 12h.
  /// [loginRemote] delegates here for backwards compatibility.
  Future<LoginResult> login(
    String username,
    String password, {
    bool remember = false,
  }) async {
    final res = await _dio.post(
      '/api/auth/login',
      data: {
        'username': username,
        'password': password,
        'remember': remember,
      },
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return LoginResult(
      sessionToken: data['session_token'] as String? ?? '',
      role: data['role'] as String? ?? 'user',
      permissions: AccountPermissions.fromJson(
        data['permissions'] as Map<String, dynamic>?,
      ),
    );
  }

  /// Changes an account's password. For the session's own account the
  /// current password is required; an admin session may change anyone's.
  Future<void> changeAccountPassword(
    String id, {
    String currentPassword = '',
    required String newPassword,
  }) async {
    await _dio.post(
      '/api/accounts/$id/password',
      data: {'current_password': currentPassword, 'new_password': newPassword},
    );
  }

  /// Lists all accounts (metadata only, never password hashes).
  Future<List<Map<String, dynamic>>> listAccounts() async {
    final res = await _dio.get('/api/accounts');
    return _guardList<Map<String, dynamic>>(res.data);
  }

  /// Creates an account with the given role ("admin"|"user"). [permissions]
  /// is only meaningful for role "user" — the backend discards it for
  /// "admin" (see config.AccountPermissions' doc comment).
  Future<void> createAccount(
    String username,
    String password,
    String role, {
    AccountPermissions permissions = const AccountPermissions(),
  }) async {
    await _dio.post('/api/accounts', data: {
      'username': username,
      'password': password,
      'role': role,
      'permissions': permissions.toJson(),
    });
  }

  /// Updates an existing "user"-role account's permission checkboxes
  /// (Faz 5.1.1) — admin-only, no-op backend-side for an "admin" account.
  Future<void> updateAccountPermissions(
    String id,
    AccountPermissions permissions,
  ) async {
    await _dio.put('/api/accounts/$id/permissions', data: permissions.toJson());
  }

  /// Deletes an account (refuses the last admin — backend-enforced).
  Future<void> deleteAccount(String id) async {
    await _dio.delete('/api/accounts/$id');
  }

  // ─── Health check ───────────────────────────────────────────────

  /// Returns true if the Go backend is reachable.
  Future<bool> isAlive() async {
    try {
      await _dio.get('/api/version');
      return true;
    } on DioException catch (e) {
      // Any HTTP response means the backend answered — a 401 (needs
      // credentials; the normal state of /api/version on a LAN-bound
      // server before the user logs in) is proof it is alive, not proof
      // it is down. Only transport-level failures (connection refused,
      // timeouts) mean "no server". BUG-ONB3: on the Raspberry Pi the
      // token-less /api/version 401'd, isAlive() reported false, and the
      // whole GUI showed "Sunucuya bağlanılamıyor" for the entire 30s
      // poll window — including right after a successful login, when the
      // auth gate closed but the stale false was still on screen.
      return e.response != null;
    } catch (_) {
      return false;
    }
  }

  // ─── Client tracking ──────────────────────────────────────────────
  //
  // Lets a backend spawned on demand for a terminal session (see
  // internal/app/clients.go, internal/replcli's own heartbeat loop) know
  // this GUI is attached, so it doesn't shut itself down just because the
  // terminal that started it exits — and, since there's no reliable
  // window-close hook on desktop today, lets a backend notice this GUI
  // going away by simply no longer hearing from it (the backend prunes a
  // client that misses ~3 heartbeats). A standalone backend that never had
  // auto-shutdown armed just tracks this harmlessly.

  /// Registers this GUI instance as a client and returns its ID, to pass to
  /// [heartbeatClient]. Returns null if the backend doesn't support this
  /// (older build) or isn't reachable — callers should just skip
  /// heartbeating in that case, nothing else depends on it.
  Future<String?> registerClient() async {
    try {
      final resp = await _dio.post('/api/clients/register');
      return resp.data['client_id'] as String?;
    } catch (e) {
      return null;
    }
  }

  /// Refreshes clientId's last-seen time on the backend. Errors are
  /// swallowed — a missed heartbeat is exactly what the backend's
  /// staleness window tolerates.
  Future<void> heartbeatClient(String clientId) async {
    try {
      await _dio.post('/api/clients/heartbeat', data: {'client_id': clientId});
    } catch (e) {
      // best-effort — see class doc above
    }
  }

  /// A graceful goodbye — call when this GUI instance is actually quitting
  /// (not minimizing to tray), so an on-demand backend with no other
  /// attached client shuts itself down immediately instead of waiting out
  /// the ~90s staleness window. Best-effort like the calls above: the
  /// process is exiting either way, so a failed request here changes
  /// nothing except how quickly a lingering on-demand backend notices.
  Future<void> unregisterClient(String clientId) async {
    try {
      await _dio.post('/api/clients/unregister', data: {'client_id': clientId});
    } catch (e) {
      // best-effort — see class doc above
    }
  }

  /// Reports this client's current wall-clock UTC offset so every routine's
  /// stored Schedule.UTCOffsetMinutes (see its doc comment, BUG_REPORT TD-1)
  /// gets corrected to match. UTCOffsetMinutes freezes at routine-creation
  /// time and is never otherwise touched again, so without this a DST
  /// transition (or relocating to a new timezone) leaves every existing
  /// routine firing at the wrong wall-clock time forever. Called once per
  /// fresh client registration (see connectionStatusProvider in
  /// chat_provider.dart) rather than every heartbeat — cheap either way
  /// (the backend no-ops routines whose offset already matches), but a
  /// DST/relocation correction only actually needs to happen once per
  /// reconnect, not every 30s. Best-effort like the client-tracking calls
  /// above: nothing else depends on this succeeding on any given tick.
  Future<void> syncRoutineUtcOffset() async {
    try {
      await _dio.post(
        '/api/routines/sync-offset',
        data: {'utc_offset_minutes': DateTime.now().timeZoneOffset.inMinutes},
      );
    } catch (e) {
      // best-effort — see class doc above
    }
  }

  // ─── Provider Management ─────────────────────────────────────────

  /// Get all provider configs.
  Future<List<ProviderConfig>> getProviders() async {
    final res = await _dio.get('/api/providers');
    if (res.data is List) {
      return (_guard<List>(res.data))
          .map((e) => ProviderConfig.fromJson(e as Map<String, dynamic>))
          .toList();
    }
    return [];
  }

  /// Update a provider config.
  Future<void> updateProvider(ProviderConfig config) async {
    await _dio.put('/api/providers', data: config.toJson());
  }

  /// Saves [config] in place of the provider called [oldName]. Everything that
  /// uses the provider (chats, Orchestra, decisions, pictures) moves along.
  Future<void> renameProvider(String oldName, ProviderConfig config) async {
    await _dio.put(
      '/api/providers',
      data: {...config.toJson(), 'original_name': oldName},
    );
  }

  /// Delete a provider config. [name] disambiguates when multiple providers
  /// share the same type (the backend deletes by name when given).
  Future<void> deleteProvider(String type, {String? name}) async {
    await _dio.delete(
      '/api/providers',
      data: {'type': type, if (name != null && name.isNotEmpty) 'name': name},
    );
  }

  /// Which reasoning-effort labels [type] + [model] actually accept.
  /// Subscriptions uses the online CLIProxyAPI capability catalog.
  /// openrouter/claude/gemini/ollama are queried live against that
  /// specific model's real capabilities; every other type has no known
  /// capability signal and always returns empty (see the backend's
  /// effort.go package doc comment for why — no static guessed lists
  /// exist anymore). Empty list means "this provider/model has no effort
  /// concept" — the caller should hide the control entirely rather than
  /// show an empty dropdown.
  Future<List<String>> getEffortLevels(String type, {String? model}) async {
    final res = await _dio.get('/api/providers/effort-levels', queryParameters: {
      'type': type,
      if (model != null && model.isNotEmpty) 'model': model,
    });
    final data = _guard<Map<String, dynamic>>(res.data);
    final levels = data['levels'];
    if (levels is List) {
      return levels.map((e) => e.toString()).toList();
    }
    return [];
  }

  /// Test a provider connection.
  Future<Map<String, dynamic>> testProvider(ProviderConfig config) async {
    final res = await _dio.post('/api/providers/test', data: config.toJson());
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// List available models for any OpenAI-compatible provider type (generic
  /// counterpart to [fetchOpenRouterModels] — used by OpenCode Zen/Go so the
  /// user picks from the API's real model list instead of typing one by hand).
  Future<Map<String, dynamic>> fetchProviderModels({
    required String type,
    required String apiKey,
    String? baseUrl,
  }) async {
    final res = await _dio.post(
      '/api/providers/models',
      data: {'type': type, 'api_key': apiKey, 'base_url': baseUrl ?? ''},
    );
    return _guard<Map<String, dynamic>>(res.data);
  }

  // ─── Subscriptions (bundled CLIProxyAPI sidecar) ─────────────────

  /// Settings → Subscriptions state. Side-effect free: it never starts the
  /// sidecar, so reading it is always safe.
  Future<SubscriptionsState> getSubscriptions() async {
    final res = await _dio.get('/api/subscriptions');
    return SubscriptionsState.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Begins a browser sign-in for [provider] (antigravity | claude | codex) and
  /// returns the vendor URL. The sidecar opens the browser itself; the URL is
  /// the copyable fallback. Poll [getSubscriptions] until the account appears.
  Future<String> startSubscriptionLogin(String provider) async {
    final res = await _dio.post('/api/subscriptions', data: {'action': 'login', 'provider': provider});
    return _guard<Map<String, dynamic>>(res.data)['auth_url'] as String? ?? '';
  }

  /// Hands the sidecar the OAuth callback URL a browser on another machine
  /// could not deliver (the sign-in ended on a localhost page). See
  /// cliproxy.Manager.SubmitCallbackURL — the vendors' loopback redirect_uri
  /// leaves no other way in.
  Future<SubscriptionsState> submitSubscriptionCallback(String callbackUrl) async {
    final res = await _dio.post('/api/subscriptions',
        data: {'action': 'submit_callback', 'callback_url': callbackUrl});
    return SubscriptionsState.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<SubscriptionsState> cancelSubscriptionLogin() async {
    final res = await _dio.post('/api/subscriptions', data: {'action': 'cancel_login'});
    return SubscriptionsState.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Removes [provider]'s stored credential; with no account left the backend
  /// also stops the sidecar and removes the Subscriptions provider.
  Future<SubscriptionsState> logoutSubscription(String provider) async {
    final res = await _dio.post('/api/subscriptions', data: {'action': 'logout', 'provider': provider});
    return SubscriptionsState.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Clears a provider's entitlement-ended marker and re-checks its usage
  /// allowance so a renewed plan becomes available without signing out.
  Future<SubscriptionsState> recheckSubscription(String provider) async {
    final res = await _dio.post('/api/subscriptions', data: {'action': 'recheck', 'provider': provider});
    return SubscriptionsState.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// The live model list of a CONFIGURED provider (by name) plus the model it
  /// currently uses. The stored API key is used on the backend and never comes
  /// back. [ProviderModelList.error] says why the list is empty when it failed.
  ///
  /// [fresh] lets the backend wait a moment for current quota figures instead of
  /// answering from its cache — for a background refresh, never for opening a UI.
  Future<ProviderModelList> listProviderModels(String name, {bool fresh = false}) async {
    final res = await _dio.get('/api/providers/model', queryParameters: {'name': name, if (fresh) 'fresh': '1'});
    return ProviderModelList.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// How full [chatId]'s context window is, what it is made of, and — for a
  /// Subscriptions model — the account's allowance meters (GET /api/context).
  /// Cheap: the backend answers from what the last turn recorded and its quota
  /// cache, never from a model call.
  Future<ContextReport> getContextReport(String chatId) async {
    final res = await _dio.get('/api/context', queryParameters: {'chat_id': chatId});
    return ContextReport.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Switch one provider's model, changing nothing else about its config. With
  /// [activate] it also becomes the active provider — a selector needs one call.
  Future<void> setProviderModel(String name, String model, {bool activate = false}) async {
    await _dio.put('/api/providers/model', data: {'name': name, 'model': model, 'activate': activate});
  }

  /// Get active provider.
  Future<String> getActiveProvider() async {
    final res = await _dio.get('/api/providers/active');
    return res.data['provider'] as String? ?? '';
  }

  /// Set active provider.
  Future<void> setActiveProvider(String type) async {
    await _dio.put('/api/providers/active', data: {'provider': type});
  }

  // ─── TTS Provider Management (Faz 2) ───────────────────────────────

  /// Get all external TTS provider configs.
  Future<List<TTSProviderConfig>> getTTSProviders() async {
    final res = await _dio.get('/api/tts/providers');
    if (res.data is List) {
      return (_guard<List>(res.data))
          .map((e) => TTSProviderConfig.fromJson(e as Map<String, dynamic>))
          .toList();
    }
    return [];
  }

  /// Update (add or edit) a TTS provider config.
  Future<void> updateTTSProvider(TTSProviderConfig config) async {
    await _dio.put('/api/tts/providers', data: config.toJson());
  }

  /// Delete a TTS provider config by type, disambiguated by [name] when given.
  Future<void> deleteTTSProvider(String type, {String? name}) async {
    await _dio.delete(
      '/api/tts/providers',
      data: {'type': type, if (name != null && name.isNotEmpty) 'name': name},
    );
  }

  /// Test a TTS provider connection (a real, short synthesis call).
  Future<Map<String, dynamic>> testTTSProvider(TTSProviderConfig config) async {
    final res = await _dio.post(
      '/api/tts/providers/test',
      data: config.toJson(),
    );
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Live-fetch an external TTS provider's available voices (ElevenLabs
  /// `GET /v1/voices`). Providers without a discovery endpoint (OpenAI,
  /// Custom) make the backend return 400 with a "not supported" message,
  /// which surfaces here as a DioException — callers fall back to the
  /// free-text voice field.
  Future<List<TTSProviderVoice>> fetchTTSProviderVoices(
    String type,
    String apiKey,
  ) async {
    final res = await _dio.post(
      '/api/tts/providers/voices',
      data: {'type': type, 'api_key': apiKey},
    );
    final raw = _guard<Map<String, dynamic>>(res.data)['voices'];
    if (raw is! List) return const [];
    return raw
        .whereType<Map<String, dynamic>>()
        .map(TTSProviderVoice.fromJson)
        .where((v) => v.id.isNotEmpty)
        .toList();
  }

  /// Live-fetch a TTS provider's model ids, TTS-capable only (ElevenLabs
  /// `GET /v1/models` filtered on can_do_text_to_speech). Same fallback
  /// behaviour as fetchTTSProviderVoices for providers without discovery.
  Future<List<String>> fetchTTSProviderModels(String type, String apiKey) async {
    final res = await _dio.post(
      '/api/tts/providers/models',
      data: {'type': type, 'api_key': apiKey},
    );
    final raw = _guard<Map<String, dynamic>>(res.data)['models'];
    if (raw is! List) return const [];
    return raw
        .whereType<Map<String, dynamic>>()
        .where((m) => m['can_do_text_to_speech'] as bool? ?? true)
        .map((m) => m['model_id'] as String? ?? '')
        .where((id) => id.isNotEmpty)
        .toList();
  }

  // ─── STT (speech-to-text) Provider Management ──────────────────────
  // Mirrors the TTS provider CRUD above; backend: /api/stt/providers
  // (GET list, PUT upsert, DELETE by type[+name]). No test endpoint.

  /// Get all external STT provider configs.
  Future<List<STTProviderConfig>> getSTTProviders() async {
    final res = await _dio.get('/api/stt/providers');
    if (res.data is List) {
      return (_guard<List>(res.data))
          .map((e) => STTProviderConfig.fromJson(e as Map<String, dynamic>))
          .toList();
    }
    return [];
  }

  /// Update (add or edit) an STT provider config.
  Future<void> updateSTTProvider(STTProviderConfig config) async {
    await _dio.put('/api/stt/providers', data: config.toJson());
  }

  /// Delete an STT provider config by type, disambiguated by [name] when given.
  Future<void> deleteSTTProvider(String type, {String? name}) async {
    await _dio.delete(
      '/api/stt/providers',
      data: {'type': type, if (name != null && name.isNotEmpty) 'name': name},
    );
  }

  // ─── TTS Local Voice Store (Faz 2.6 — fully offline, no API key) ──

  /// Get the curated voice catalog + already-downloaded voices + any
  /// in-flight download progress, in one call.
  Future<TTSVoiceStoreState> getTTSVoices() async {
    final res = await _dio.get('/api/tts/voices');
    return TTSVoiceStoreState.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Start downloading a curated voice in the background.
  Future<void> downloadTTSVoice(
    String locale,
    String name,
    String quality,
  ) async {
    await _dio.post(
      '/api/tts/voices/download',
      data: {'locale': locale, 'name': name, 'quality': quality},
    );
  }

  /// Delete a downloaded voice's files.
  Future<void> deleteTTSVoice(String id) async {
    await _dio.delete('/api/tts/voices', data: {'id': id});
  }

  /// Point the local Piper synthesizer at a downloaded voice.
  Future<void> selectTTSVoice(String id) async {
    await _dio.post('/api/tts/voices/select', data: {'id': id});
  }

  // ─── Live Mode v2 (Phase 1: top-level selector only) ───────────────
  // See docs/plans/PLAN_live_mode_v2.md. Per-engine config (API keys,
  // model/voice choice) is a later phase's own endpoint(s).

  Future<LiveModeConfig> getLiveModeConfig() async {
    final res = await _dio.get('/api/livemode/active');
    return LiveModeConfig.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<void> updateLiveModeConfig(LiveModeConfig cfg) async {
    await _dio.put('/api/livemode/active', data: cfg.toJson());
  }

  // ─── Live Mode v2 (Phase 3: per-engine config CRUD) ─────────────────

  Future<List<LiveModeEngineConfig>> getLiveModeEngines() async {
    final res = await _dio.get('/api/livemode/engines');
    if (res.data is List) {
      return (_guard<List>(res.data))
          .map((e) => LiveModeEngineConfig.fromJson(e as Map<String, dynamic>))
          .toList();
    }
    return [];
  }

  Future<void> updateLiveModeEngine(LiveModeEngineConfig cfg) async {
    await _dio.put('/api/livemode/engines', data: cfg.toJson());
  }

  Future<void> deleteLiveModeEngine(String type) async {
    await _dio.delete('/api/livemode/engines', data: {'type': type});
  }

  // ─── Live Mode v2 (Phase 4: live model discovery) ───────────────────

  /// Fetches the live-discovered model list for one engine, straight from
  /// that provider's own API (server-side — the Flutter client never talks
  /// to Google/OpenAI/ElevenLabs directly, see PLAN_live_mode_v2.md §3/§5.1).
  /// Throws if the engine has no discovery endpoint (e.g. "custom").
  Future<List<LiveModeModelInfo>> listLiveModeEngineModels(
    String type,
    String apiKey,
  ) async {
    final res = await _dio.post(
      '/api/livemode/engines/models',
      data: {'type': type, 'api_key': apiKey},
    );
    final body = _guard<Map<String, dynamic>>(res.data);
    if (body['status'] == 'error') {
      // The backend always answers 200 here (see handleLiveModeEngineModels)
      // so a real failure — bad key, rate limit, network error — never
      // reaches Dio's error path; it has to be checked explicitly. Thrown
      // as a plain Exception so FriendlyError.describeGeneric's fallback
      // path (_stripExceptionPrefix) surfaces this message verbatim
      // instead of the generic "Something went wrong."
      throw Exception(body['error'] as String? ?? 'unknown error');
    }
    final list = (body['models'] as List<dynamic>?) ?? const [];
    return list
        .map((e) => LiveModeModelInfo.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  // ─── Orchestra Mode ───────────────────────────────────────────────

  /// Get orchestra config.
  Future<OrchestraConfig> getOrchestraConfig() async {
    final res = await _dio.get('/api/orchestra/config');
    return OrchestraConfig.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Update orchestra config.
  Future<void> updateOrchestraConfig(OrchestraConfig config) async {
    await _dio.put('/api/orchestra/config', data: config.toJson());
  }

  // ─── Agent Mode ───────────────────────────────────────────────────

  /// Get agent enabled status.
  Future<bool> getAgentEnabled() async {
    final res = await _dio.get('/api/agent/enabled');
    return res.data['enabled'] as bool? ?? false;
  }

  /// Set agent enabled status.
  Future<void> setAgentEnabled(bool enabled) async {
    await _dio.put('/api/agent/enabled', data: {'enabled': enabled});
  }

  /// Get on-demand tool loading status.
  Future<bool> getOnDemandTools() async {
    final res = await _dio.get('/api/agent/on-demand-tools');
    return res.data['enabled'] as bool? ?? true;
  }

  /// Set on-demand tool loading status.
  Future<void> setOnDemandTools(bool enabled) async {
    await _dio.put('/api/agent/on-demand-tools', data: {'enabled': enabled});
  }

  /// How long one agent answer may take, in minutes (0 = no limit).
  Future<int> getAgentTurnLimit() async {
    final res = await _dio.get('/api/agent/turn-limit');
    final minutes = _guard<Map<String, dynamic>>(res.data)['minutes'];
    if (minutes is! int) throw Exception('turn limit missing');
    return minutes;
  }

  Future<void> setAgentTurnLimit(int minutes) async {
    await _dio.put('/api/agent/turn-limit', data: {'minutes': minutes});
  }

  /// Send permission response. [reason] is what the person wrote next to a
  /// refusal; the agent reads it.
  Future<void> handleAgentPermission(
    String requestId,
    String policy, {
    String reason = '',
  }) async {
    await _dio.post(
      '/api/agent/permission',
      data: {
        'request_id': requestId,
        'policy': policy,
        if (reason.isNotEmpty) 'reason': reason,
      },
    );
  }

  /// Tells the backend that the question is in front of a person, so it waits
  /// longer. Returns how many seconds are left.
  Future<int?> agentPermissionSeen(
    String requestId, {
    required bool visible,
  }) async {
    final res = await _dio.post(
      '/api/agent/permission/seen',
      data: {'request_id': requestId, 'visible': visible},
    );
    final data = res.data;
    return data is Map && data['wait_secs'] is int
        ? data['wait_secs'] as int
        : null;
  }

  /// Get persistent agent permissions.
  Future<List<Map<String, dynamic>>> getAgentPermissions() async {
    final res = await _dio.get('/api/agent/permissions');
    if (res.data is List) {
      return _guardList<Map<String, dynamic>>(res.data);
    }
    return [];
  }

  /// Revoke a specific agent permission by ID.
  Future<void> revokeAgentPermission(String id) async {
    await _dio.delete('/api/agent/permissions', queryParameters: {'id': id});
  }

  /// Clear all agent permissions.
  Future<void> clearAgentPermissions() async {
    await _dio.delete('/api/agent/permissions');
  }

  /// The last file change the agent made in [chatId], or null when there is none.
  Future<AgentUndoInfo?> peekAgentUndo(String chatId) async {
    try {
      final res = await _dio.get(
        '/api/agent/undo',
        queryParameters: {'chat_id': chatId},
      );
      return AgentUndoInfo.fromJson(_guard<Map<String, dynamic>>(res.data));
    } on DioException catch (e) {
      if (e.response?.statusCode == 404) return null;
      rethrow;
    }
  }

  /// Takes back the change [id] of [chatId]. A file that was changed since is not
  /// overwritten; [keepBoth] writes the earlier version next to it.
  Future<AgentUndoInfo> undoAgentEdit(
    String chatId,
    String id, {
    bool keepBoth = false,
  }) async {
    final res = await _dio.post(
      '/api/agent/undo',
      data: {'chat_id': chatId, 'id': id, 'keep_both': keepBoth},
    );
    return AgentUndoInfo.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// What the agent turn [turnId] of [chatId] changed, with the changed lines.
  Future<List<AgentFileChange>> agentTurnChanges(
    String chatId,
    String turnId,
  ) async {
    final res = await _dio.get(
      '/api/agent/changes',
      queryParameters: {'chat_id': chatId, 'turn_id': turnId},
    );
    return AgentFileChange.listFromJson(res.data);
  }

  /// Puts these files (or only [name]) back to how they were before the turn.
  /// Files that were changed after it are left alone and returned as kept.
  Future<({List<String> restored, List<String> kept})> undoAgentTurn(
    String chatId,
    String turnId, {
    String name = '',
  }) async {
    final res = await _dio.post(
      '/api/agent/changes',
      data: {'chat_id': chatId, 'turn_id': turnId, 'name': name},
    );
    final data = res.data;
    List<String> names(String key) => [
          if (data is Map && data[key] is List)
            for (final n in data[key] as List) '$n',
        ];
    return (restored: names('restored'), kept: names('kept'));
  }

  /// Get auto-permission mode (Shift+Tab).
  Future<bool> getAgentAutoPermission() async {
    final res = await _dio.get('/api/agent/auto-permission');
    return res.data['enabled'] as bool? ?? false;
  }

  /// Set auto-permission mode (Shift+Tab).
  Future<void> setAgentAutoPermission(bool enabled) async {
    await _dio.put('/api/agent/auto-permission', data: {'enabled': enabled});
  }

  // ─── Skills ──────────────────────────────────────────────────

  /// List all installed skills.
  Future<List<Map<String, dynamic>>> listSkills() async {
    final res = await _dio.get('/api/skills/list');
    if (res.data is List) {
      return _guardList<Map<String, dynamic>>(res.data);
    }
    return [];
  }

  /// Get a specific skill by name.
  Future<Map<String, dynamic>> getSkill(String name) async {
    final res = await _dio.get('/api/skills/get/$name');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Install a skill from a local path.
  Future<Map<String, dynamic>> installSkill(String path) async {
    final res = await _dio.post('/api/skills/install', data: {'path': path});
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Remove an installed skill.
  Future<void> removeSkill(String name) async {
    await _dio.delete('/api/skills/remove/$name');
  }

  /// Get the skill names currently active for one chat.
  Future<List<String>> getActiveSkills(String chatId) async {
    final res = await _dio.get('/api/skills/active-list', queryParameters: {'chat_id': chatId});
    if (res.data is Map && res.data['names'] is List) {
      return (res.data['names'] as List).cast<String>();
    }
    return [];
  }

  // ─── Version Check ───────────────────────────────────────────

  /// Get current app version from backend.
  Future<String> getVersion() async {
    final res = await _dio.get('/api/version');
    return res.data['version'] as String? ?? 'unknown';
  }

  /// Check if a newer version is available.
  /// Returns a map with current, latest, and error fields.
  Future<Map<String, dynamic>> checkVersion() async {
    try {
      final res = await _dio.get('/api/version/check');
      return _guard<Map<String, dynamic>>(res.data);
    } catch (e) {
      return {'current': 'unknown', 'latest': null, 'error': e.toString()};
    }
  }

  // ─── In-app update ─────────────────────────────────────────────

  /// Ask the backend whether a newer Memo (or engine component) exists.
  /// Throws on failure; the provider that calls this keeps it ambient.
  Future<Map<String, dynamic>> checkForUpdate({bool force = false}) async {
    final res = await _dio.get(
      '/api/update/check',
      queryParameters: force ? {'force': '1'} : null,
    );
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Start an update: kind "app", or kind "component" with a component name.
  /// The backend answers at once; poll [getUpdateStatus] for progress.
  Future<void> applyUpdate(String kind, {String component = ''}) async {
    await _dio.post('/api/update/apply', data: {'kind': kind, 'component': component});
  }

  /// Progress of the running update.
  Future<Map<String, dynamic>> getUpdateStatus() async {
    final res = await _dio.get('/api/update/status');
    return _guard<Map<String, dynamic>>(res.data);
  }

  // ─── Telemetry (optional anonymous daily summary) ──────────────

  /// Where the person's answer stands. Ambient: callers keep failures quiet.
  Future<Map<String, dynamic>> getTelemetryStatus() async {
    final res = await _dio.get('/api/telemetry/status');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// The exact report that would be sent next ({day, empty, json}).
  Future<Map<String, dynamic>> getTelemetryPreview() async {
    final res = await _dio.get('/api/telemetry/preview');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Record an explicit yes ([share] true) or no. Returns the new status.
  Future<Map<String, dynamic>> setTelemetryConsent(bool share) async {
    final res = await _dio.post('/api/telemetry/consent', data: {'share': share});
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Give this install a new random id; the old one is forgotten server-side.
  Future<Map<String, dynamic>> resetTelemetryId() async {
    final res = await _dio.post('/api/telemetry/reset-id', data: <String, dynamic>{});
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Delete this install's data on the server and stop sharing.
  Future<Map<String, dynamic>> deleteTelemetryData() async {
    final res = await _dio.post('/api/telemetry/delete', data: <String, dynamic>{});
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// The switch "Only on this computer": {enabled, local_model_on_this_computer}.
  Future<Map<String, dynamic>> getOnlyThisComputer() async {
    final res = await _dio.get('/api/privacy/only-this-computer');
    return _guard<Map<String, dynamic>>(res.data);
  }

  Future<Map<String, dynamic>> setOnlyThisComputer(bool on) async {
    final res = await _dio.put('/api/privacy/only-this-computer', data: {'enabled': on});
    return _guard<Map<String, dynamic>>(res.data);
  }

  // ─── WhatsApp ──────────────────────────────────────────────────

  /// Get WhatsApp connection status.
  Future<Map<String, dynamic>> getWhatsAppStatus() async {
    final res = await _dio.get('/api/whatsapp/status');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Start WhatsApp connection (triggers QR pairing if not logged in).
  Future<Map<String, dynamic>> startWhatsApp() async {
    final res = await _dio.post('/api/whatsapp/start');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Which messages of other people an AI model may read (owner only).
  Future<Map<String, dynamic>> getMessageReading() async {
    final res = await _dio.get('/api/message-reading');
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  Future<Map<String, dynamic>> updateMessageReading(Map<String, dynamic> patch) async {
    final res = await _dio.put('/api/message-reading', data: patch);
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// Stop/disconnect WhatsApp (keeps session).
  Future<void> stopWhatsApp() async {
    await _dio.post('/api/whatsapp/stop');
  }

  /// Logout WhatsApp (removes session — next connect will show QR again).
  /// [deleteMessages] also deletes the messages Memo stored on its computer.
  Future<void> logoutWhatsApp({bool deleteMessages = false}) async {
    await _dio.post('/api/whatsapp/logout', data: {'delete_messages': deleteMessages});
  }

  /// Send a WhatsApp message.
  Future<Map<String, dynamic>> sendWhatsApp(String jid, String text) async {
    final res = await _dio.post(
      '/api/whatsapp/send',
      data: {'jid': jid, 'text': text},
    );
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Search WhatsApp messages.
  Future<List<dynamic>> searchWhatsApp(String query) async {
    final res = await _dio.get(
      '/api/whatsapp/search',
      queryParameters: {'q': query},
    );
    return (_guard<List<dynamic>?>(res.data)) ?? [];
  }

  /// Get WhatsApp chat list.
  Future<List<dynamic>> getWhatsAppChats() async {
    final res = await _dio.get('/api/whatsapp/chats');
    return (_guard<List<dynamic>?>(res.data)) ?? [];
  }

  /// Get messages for a specific WhatsApp chat.
  Future<List<dynamic>> getWhatsAppMessages(String jid) async {
    final res = await _dio.get(
      '/api/whatsapp/messages',
      queryParameters: {'jid': jid},
    );
    return (_guard<List<dynamic>?>(res.data)) ?? [];
  }

  /// Full URL for a chat's profile picture (served and cached by the backend).
  /// Used directly with Image.network; falls back to a letter avatar on 404.
  /// [full] requests the full-resolution photo instead of the list thumbnail.
  String whatsAppAvatarUrl(String jid, {bool full = false}) =>
      '$baseUrl/api/whatsapp/avatar?jid=${Uri.encodeComponent(jid)}'
      '${full ? '&full=1' : ''}';

  /// Downloads a chat's profile picture bytes (full-res by default) — used to
  /// save the photo to disk from the enlarged preview.
  Future<Uint8List> fetchWhatsAppAvatarBytes(
    String jid, {
    bool full = true,
  }) async {
    final res = await _dio.get(
      '/api/whatsapp/avatar',
      queryParameters: {'jid': jid, if (full) 'full': '1'},
      options: Options(responseType: ResponseType.bytes),
    );
    return Uint8List.fromList(_guard<List<int>>(res.data));
  }

  /// Get WhatsApp message statistics.
  Future<Map<String, dynamic>> getWhatsAppStats() async {
    final res = await _dio.get('/api/whatsapp/stats');
    return _guard<Map<String, dynamic>>(res.data);
  }

  // ─── Web Search ────────────────────────────────────────────────

  /// Whether web-search mode is on (every message enriched with live results).
  Future<bool> getWebSearchEnabled() async {
    final res = await _dio.get('/api/websearch');
    return _guard<Map<String, dynamic>>(res.data)['enabled'] == true;
  }

  /// Enable/disable web-search mode.
  Future<void> setWebSearchEnabled(bool enabled) async {
    await _dio.post('/api/websearch', data: {'enabled': enabled});
  }

  // ─── Image routing ───────────────────────────────────────────────

  /// Whether a picture asked for in chat is routed to an image model on its own,
  /// and which default image model API providers use.
  Future<ImageConfig> getImageConfig() async {
    final res = await _dio.get('/api/image/config');
    return ImageConfig.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Change any of the image routing settings; omitted ones keep their value.
  /// A default image model needs both a provider and a model (or neither).
  Future<ImageConfig> setImageConfig({
    bool? autoRoute,
    String? defaultProvider,
    String? defaultModel,
  }) async {
    final res = await _dio.put('/api/image/config', data: {
      'auto_route': ?autoRoute,
      'default_provider': ?defaultProvider,
      'default_model': ?defaultModel,
    });
    return ImageConfig.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  // ─── Browser Engine ──────────────────────────────────────────────

  /// Whether a Chromium-family browser engine is installed/available.
  Future<bool> getBrowserInstalled() async {
    final res = await _dio.get('/api/browser');
    return _guard<Map<String, dynamic>>(res.data)['installed'] == true;
  }

  /// Whether the browser engine stays running between fetches (true) or is
  /// launched fresh and closed after each one (false, the RAM-light default).
  Future<bool> getBrowserKeepAlive() async {
    final res = await _dio.get('/api/browser');
    return _guard<Map<String, dynamic>>(res.data)['keep_alive'] == true;
  }

  Future<void> setBrowserKeepAlive(bool keepAlive) async {
    await _dio.put('/api/browser', data: {'keep_alive': keepAlive});
  }

  /// Starts downloading the browser engine (if not already installed) in
  /// the background and returns right away — poll getBrowserInstallProgress
  /// for status, same pattern as downloadModel/getDownloadProgress.
  Future<void> installBrowserEngine() async {
    await _dio.post('/api/browser/install');
  }

  /// Current (or most recently finished) browser-engine install attempt.
  Future<BrowserInstallProgress> getBrowserInstallProgress() async {
    final res = await _dio.get('/api/browser/install/progress');
    return BrowserInstallProgress.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  // ─── Direct (non-agent) interactive browser-session control ───
  // BrowserPane's own URL bar / click-on-screenshot / scroll-wheel / close
  // button — the user driving the browser themselves, not the agent
  // deciding to. See internal/app/browser_session_manual.go.

  Future<BrowserSessionAction> navigateBrowserSession(String url) async {
    final res = await _dio.post('/api/browser/session/navigate', data: {'url': url});
    return BrowserSessionAction.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<BrowserSessionAction> clickBrowserSession(double x, double y) async {
    final res = await _dio.post('/api/browser/session/click', data: {'x': x, 'y': y});
    return BrowserSessionAction.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<BrowserSessionAction> scrollBrowserSession(int dx, int dy) async {
    final res = await _dio.post('/api/browser/session/scroll', data: {'dx': dx, 'dy': dy});
    return BrowserSessionAction.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Types [text] into whatever the user focused by clicking on the
  /// screenshot, then presses Enter when [enter] is set — the pane's keyboard.
  Future<BrowserSessionAction> typeBrowserSession(String text, {bool enter = false}) async {
    final res = await _dio.post('/api/browser/session/type', data: {'text': text, 'enter': enter});
    return BrowserSessionAction.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  Future<void> closeBrowserSession() async {
    await _dio.post('/api/browser/session/close');
  }

  Future<BrowserSessionStatus> getBrowserSessionStatus() async {
    final res = await _dio.get('/api/browser/session/status');
    return BrowserSessionStatus.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Get WhatsApp chat mode state.
  Future<bool> getWhatsAppChatMode() async {
    final res = await _dio.get('/api/whatsapp/chat-mode');
    return _guard<Map<String, dynamic>>(res.data)['enabled'] == true;
  }

  /// Set WhatsApp chat mode.
  Future<void> setWhatsAppChatMode(bool enabled) async {
    await _dio.post('/api/whatsapp/chat-mode', data: {'enabled': enabled});
  }

  /// Get whether the WhatsApp self-chat assistant is enabled — Memo
  /// auto-replying to messages in the user's own "Message Yourself" chat.
  Future<bool> getWhatsAppSelfChatAssistant() async {
    final res = await _dio.get('/api/whatsapp/self-chat-assistant');
    return _guard<Map<String, dynamic>>(res.data)['enabled'] == true;
  }

  /// Set whether the WhatsApp self-chat assistant is enabled.
  Future<void> setWhatsAppSelfChatAssistant(bool enabled) async {
    await _dio.put('/api/whatsapp/self-chat-assistant', data: {'enabled': enabled});
  }

  /// Send a message in WhatsApp chat mode (streaming SSE).
  /// Yields parsed [StreamChunk]s — agent tool events arrive with
  /// finishReason == 'agent_event' (their content is JSON), real reply text
  /// arrives as plain content chunks. The caller must distinguish the two so
  /// agent events render as status badges instead of raw JSON in the bubble.
  Stream<StreamChunk> sendWhatsAppChatStream(
    String message, {
    CancelToken? cancelToken,
  }) async* {
    try {
      final lineStream = _sseLines(
        path: '/api/whatsapp/chat-stream',
        method: 'POST',
        jsonBody: {'message': message},
        cancelToken: cancelToken,
      );
      await for (final line in lineStream) {
        if (cancelToken?.isCancelled == true) return;
        if (!line.startsWith('data: ')) continue;
        final jsonStr = line.substring(6);
        if (jsonStr == '[DONE]') return;
        try {
          final data = json.decode(jsonStr) as Map<String, dynamic>;
          final err = data['error'] as String?;
          if (err != null && err.isNotEmpty) {
            throw TurnFailedException(err);
          }
          yield StreamChunk.fromJson(data);
        } on FormatException {
          // Ignore malformed/non-JSON keep-alive lines.
        }
      }
    } on DioException catch (e) {
      // A cancelled request (e.g. the user pressed Stop) is not an error —
      // the other two stream methods (sendMessageStream, sendFileStream)
      // already special-case this; this one didn't, so stopping a WhatsApp
      // reply mid-stream surfaced a spurious "WhatsApp stream error" to the
      // user instead of just ending quietly.
      if (e.type == DioExceptionType.cancel) return;
      throw Exception('WhatsApp stream error: $e');
    }
  }

  // ─── Telegram ──────────────────────────────────────────────────

  /// Get Telegram bot connection status.
  Future<Map<String, dynamic>> getTelegramStatus() async {
    final res = await _dio.get('/api/telegram/status');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Connect (or reconnect) the Telegram bot with a token from @BotFather.
  Future<Map<String, dynamic>> connectTelegram(String botToken) async {
    final res = await _dio.post(
      '/api/telegram/connect',
      data: {'bot_token': botToken},
    );
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Re-establish the Telegram bot connection using the token already saved
  /// on the backend — no token travels from the client. For the "reconnect"
  /// action when a previously-working bot has gone dead.
  Future<Map<String, dynamic>> reconnectTelegram() async {
    final res = await _dio.post('/api/telegram/reconnect');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Pause the Telegram bot (keeps the token and linked owner chat).
  Future<void> stopTelegram() async {
    await _dio.post('/api/telegram/stop');
  }

  /// The code that makes its sender the bot's owner: `code` and
  /// `expires_in_seconds`.
  Future<Map<String, dynamic>> telegramPairingCode() async {
    final res = await _dio.post('/api/telegram/pair');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Forget the bot's owner but keep the bot; returns the new status.
  Future<Map<String, dynamic>> unlinkTelegramOwner() async {
    final res = await _dio.post('/api/telegram/unlink');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Disconnect the Telegram bot entirely (wipes the token and owner link).
  Future<void> disconnectTelegram() async {
    await _dio.post('/api/telegram/disconnect');
  }

  // ─── Swarm ──────────────────────────────────────────────────────

  /// Combined host + worker swarm status (Beta feature).
  Future<SwarmStatus> getSwarmStatus() async {
    final res = await _dio.get('/api/swarm/status');
    return SwarmStatus.fromJson(_guard<Map<String, dynamic>>(res.data));
  }

  /// Open a host room for the given GGUF path; returns the shareable room code.
  Future<String> swarmHostCreate(String modelPath) async {
    final res = await _dio.post(
      '/api/swarm/host/create',
      data: {'model_path': modelPath},
    );
    final data = _guard<Map<String, dynamic>>(res.data);
    return data['room_code'] as String? ?? '';
  }

  /// Remove a registered worker from the host room.
  Future<void> swarmHostRemoveWorker(String workerId) async {
    await _dio.post(
      '/api/swarm/host/workers/remove',
      data: {'worker_id': workerId},
    );
  }

  /// Reorder workers (order maps positionally to --tensor-split).
  Future<void> swarmHostReorderWorkers(int fromIndex, int toIndex) async {
    await _dio.post(
      '/api/swarm/host/workers/reorder',
      data: {'from_index': fromIndex, 'to_index': toIndex},
    );
  }

  /// Set one worker's percentage share of the tensor split.
  Future<void> swarmHostSetShare(String workerId, double sharePercent) async {
    await _dio.post(
      '/api/swarm/host/workers/share',
      data: {'worker_id': workerId, 'share_percent': sharePercent},
    );
  }

  /// Start the coordinator llama-server with --rpc to registered workers.
  Future<void> swarmHostStart({int ctxSize = 0}) async {
    await _dio.post('/api/swarm/host/start', data: {'ctx_size': ctxSize});
  }

  /// Stop the coordinator llama-server without closing the room.
  Future<void> swarmHostStop() async {
    await _dio.post('/api/swarm/host/stop');
  }

  /// Stop the swarm (if running) and tear down the room.
  Future<void> swarmHostClose() async {
    await _dio.post('/api/swarm/host/close');
  }

  /// Join a host room by pasting its room code (starts local rpc-server).
  Future<void> swarmJoin(String code) async {
    await _dio.post('/api/swarm/join', data: {'code': code});
  }

  /// Leave the current swarm (stop local rpc-server).
  Future<void> swarmLeave() async {
    await _dio.post('/api/swarm/leave');
  }

  // ─── Proactive Learning ─────────────────────────────────────────

  /// Get current proactive settings.
  Future<Map<String, dynamic>> getProactiveSettings() async {
    final res = await _dio.get('/api/proactive/settings');
    return _guard<Map<String, dynamic>>(res.data);
  }

  /// Update proactive settings (enabled + level).
  Future<void> setProactiveSettings(bool enabled, String level) async {
    await _dio.post(
      '/api/proactive/settings',
      data: {'enabled': enabled, 'level': level},
    );
  }

  /// List learned patterns.
  Future<List<Map<String, dynamic>>> getProactivePatterns() async {
    final res = await _dio.get('/api/proactive/patterns');
    final patterns = res.data is Map ? res.data['patterns'] : null;
    if (patterns is! List) return [];
    return _guardList<Map<String, dynamic>>(patterns);
  }

  /// Forget a specific pattern by ID.
  Future<void> forgetPattern(String id) async {
    await _dio.post('/api/proactive/patterns/forget', data: {'id': id});
  }

  /// Clear all learning data (observations + patterns).
  Future<void> clearLearningData() async {
    await _dio.post('/api/proactive/clear');
  }

  /// Get pending proactive suggestion (for mobile polling).
  Future<Map<String, dynamic>?> getPendingSuggestion() async {
    final res = await _dio.get('/api/proactive/pending');
    return res.data['pending'] as Map<String, dynamic>?;
  }

  /// Respond to a pending suggestion (yes / no / stop).
  Future<void> respondToSuggestion(String id, String response) async {
    await _dio.post(
      '/api/proactive/respond',
      data: {'id': id, 'response': response},
    );
  }

  // ─── Learning model routing ─────────────────────────────────────

  /// Get learning settings (single model mode + model id).
  Future<Map<String, dynamic>> getLearningSettings() async {
    final res = await _dio.get('/api/learning/settings');
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// Update learning settings (single model mode + model id).
  Future<void> updateLearningSettings(
    bool singleModelEnabled,
    String modelId, {
    bool? decisionEnabled,
    String decisionProvider = '',
    String decisionModel = '',
    bool? verificationEnabled,
    int verificationThreshold = 85,
    int verificationMaxRisk = 20,
  }) async {
    await _dio.put(
      '/api/learning/settings',
      data: {
        'single_model_enabled': singleModelEnabled,
        'model_id': modelId,
        if (verificationEnabled != null) ...{
          'verification_enabled': verificationEnabled,
          'verification_threshold': verificationThreshold,
          'verification_max_risk': verificationMaxRisk,
        },
        if (decisionEnabled != null) ...{
          'decision_enabled': decisionEnabled,
          'decision_provider': decisionProvider,
          'decision_model': decisionModel,
        },
      },
    );
  }

  // ─── Calendar ───────────────────────────────────────────────────

  /// List calendar events in [from, to].
  Future<List<Map<String, dynamic>>> getCalendarEvents({
    DateTime? from,
    DateTime? to,
  }) async {
    final params = <String, String>{};
    if (from != null) params['from'] = from.toUtc().toIso8601String();
    if (to != null) params['to'] = to.toUtc().toIso8601String();
    final res = await _dio.get('/api/calendar/events', queryParameters: params);
    if (res.data is List) {
      return _guardList<Map<String, dynamic>>(res.data);
    }
    return [];
  }

  /// Private reply change signals. Snapshots remain authoritative after reconnect.
  Stream<void> twinChangeStream({CancelToken? cancelToken}) async* {
    await for (final line in _sseLines(
      path: '/api/twin/events', method: 'GET', cancelToken: cancelToken,
      dioReceiveTimeout: const Duration(seconds: 300),
    )) {
      if (line.startsWith('data: ')) yield null;
    }
  }

  /// Passive change signals; reconnect and fetch a full snapshot on each one.
  Stream<void> calendarChangeStream({CancelToken? cancelToken}) async* {
    await for (final line in _sseLines(path: '/api/calendar/changes', method: 'GET',
        cancelToken: cancelToken, dioReceiveTimeout: Duration.zero)) {
      if (line.startsWith('data: ')) yield null;
    }
  }

  /// Adds a calendar event, or changes it when it has an id. For one date of an
  /// event that repeats, [all] changes the whole series.
  Future<void> saveCalendarEvent(CalendarEvent event, {bool all = false}) async {
    if (event.id.isEmpty) {
      await _dio.post('/api/calendar/events', data: event.toJson());
      return;
    }
    await _dio.put(
      '/api/calendar/events/${Uri.encodeComponent(event.id)}',
      queryParameters: {if (all) 'scope': 'all'},
      data: event.toJson(),
    );
  }

  /// Delete a calendar event: one date of a series, or all of it with its series id.
  Future<void> deleteCalendarEvent(String id) async {
    await _dio.delete('/api/calendar/events/${Uri.encodeComponent(id)}');
  }

  /// Reads an event from a sentence ("dentist Friday 3 pm"); nothing is saved.
  Future<Map<String, dynamic>> draftCalendarEvent(String text) async {
    final res = await _dio.post(
      '/api/calendar/draft',
      data: {'text': text, 'now': isoWithOffset(DateTime.now())},
      options: Options(receiveTimeout: const Duration(seconds: 90)),
    );
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// The whole calendar as an .ics file.
  Future<String> exportCalendar() async {
    final res = await _dio.get<String>(
      '/api/calendar/export.ics',
      options: Options(responseType: ResponseType.plain),
    );
    return res.data ?? '';
  }

  /// Adds the events of an .ics file; returns how many were added, known already
  /// and simplified.
  Future<Map<String, dynamic>> importCalendar(String ics) async {
    final res = await _dio.post('/api/calendar/import', data: {'ics': ics});
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// The events to remind of now; each stays until it is dismissed.
  Future<List<Map<String, dynamic>>> getDueReminders() async {
    final res = await _dio.get('/api/calendar/reminders');
    if (res.data is! List) return [];
    return _guardList<Map<String, dynamic>>(res.data);
  }

  /// Dismisses a due reminder, or hides it for [snoozeMinutes]. [start] is the
  /// event's start_time as [getDueReminders] gave it.
  Future<void> answerReminder(String eventId, String start, {int? snoozeMinutes}) async {
    await _dio.post(
      '/api/calendar/reminders/${Uri.encodeComponent(eventId)}',
      data: {
        'action': snoozeMinutes == null ? 'dismiss' : 'snooze',
        'start_time': start,
        if (snoozeMinutes != null) 'minutes': snoozeMinutes,
      },
    );
  }

  /// Whether everything Memo does by itself is paused.
  Future<bool> getEverythingPaused() async {
    final res = await _dio.get('/api/pause');
    return res.data is Map && (res.data as Map)['paused'] == true;
  }

  /// Pauses or resumes it; returns what is in force now.
  Future<bool> setEverythingPaused(bool paused) async {
    final res = await _dio.put('/api/pause', data: {'paused': paused});
    return res.data is Map && (res.data as Map)['paused'] == true;
  }

  /// What messages changed on the calendar, and what Memo asks first.
  Future<List<Map<String, dynamic>>> getCalendarNotices() async {
    final res = await _dio.get('/api/calendar/notices');
    if (res.data is! List) return [];
    return _guardList<Map<String, dynamic>>(res.data);
  }

  /// [action]: accept, undo or dismiss. [eventId] picks one of several events.
  Future<void> answerCalendarNotice(String id, String action, {String eventId = ''}) async {
    await _dio.post(
      '/api/calendar/notices/$id',
      data: {'action': action, 'event_id': eventId},
    );
  }

  /// Get calendar settings (reminder lead minutes).
  Future<Map<String, dynamic>> getCalendarSettings() async {
    final res = await _dio.get('/api/calendar/settings');
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// Update calendar settings (reminder lead minutes + time-guess toggle).
  Future<void> updateCalendarSettings(
    int reminderLeadMinutes, {
    bool disableTimeGuess = false,
  }) async {
    await _dio.put(
      '/api/calendar/settings',
      data: {
        'reminder_lead_minutes': reminderLeadMinutes,
        'disable_time_guess': disableTimeGuess,
      },
    );
  }

  // ─── Routines (scheduled automations) ────────────────────────────

  /// List configured routines.
  Future<List<Map<String, dynamic>>> getRoutines() async {
    final res = await _dio.get('/api/routines');
    if (res.data is List) {
      return _guardList<Map<String, dynamic>>(res.data);
    }
    return [];
  }

  /// Parse a free-text routine description into a draft for confirmation.
  Future<Map<String, dynamic>> parseRoutineText(String text) async {
    final res = await _dio.post('/api/routines/parse', data: {'text': text});
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// Create a routine from a (possibly user-edited) draft.
  Future<Map<String, dynamic>> createRoutine({
    required String originalText,
    required Map<String, dynamic> draft,
    String whatsAppTargetJid = '',
    bool autoApproveTools = false,
  }) async {
    final res = await _dio.post(
      '/api/routines',
      data: {
        'original_text': originalText,
        'draft': draft,
        'whatsapp_target_jid': whatsAppTargetJid,
        'auto_approve_tools': autoApproveTools,
        // Backend has no locale of its own — this is what lets it localize its
        // own generated text (notification title, context fillers, system
        // prompt) per routine (BUG-M1). See routine.Routine.Language.
        'language': L10n.locale == MemoLocale.en ? 'en' : 'tr',
        // Backend has no timezone of its own either — without this, "HH:MM"
        // is interpreted in whatever timezone the backend host happens to be
        // running in, not the user's (BUG-M4). See
        // routine.Schedule.UTCOffsetMinutes's doc comment for why this is a
        // fixed offset rather than a full IANA zone name.
        'utc_offset_minutes': DateTime.now().timeZoneOffset.inMinutes,
      },
    );
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// Where a routine can send its result besides the app.
  Future<Map<String, dynamic>> getRoutineChannels() async {
    final res = await _dio.get('/api/routines/channels');
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// The routines with news the person has not seen: a result, or a failure.
  Future<List<Map<String, dynamic>>> getRoutineNotices() async {
    final res = await _dio.get('/api/routines/notices');
    if (res.data is! List) return [];
    return _guardList<Map<String, dynamic>>(res.data);
  }

  /// Starts a routine now; its outcome shows up in [getRoutines].
  Future<void> runRoutineNow(String id) async {
    await _dio.post('/api/routines/$id/run');
  }

  Future<void> routineNoticeSeen(String id) async {
    await _dio.post('/api/routines/$id/seen');
  }

  /// Update a routine: only the fields in [routine] change.
  Future<Map<String, dynamic>> updateRoutine(
    Map<String, dynamic> routine,
  ) async {
    final id = routine['id'] as String;
    final res = await _dio.put('/api/routines/$id', data: routine);
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// Delete a routine.
  Future<void> deleteRoutine(String id) async {
    await _dio.delete('/api/routines/$id');
  }

  // ─── Mood ───────────────────────────────────────────────────────

  Future<double> getMoodScore() async {
    try {
      final res = await _dio.get('/api/mood/score');
      final v = res.data['score'];
      return (v as num?)?.toDouble() ?? 0.0;
    } catch (_) {
      return 0.0;
    }
  }

  Future<bool> getMoodEnabled() async {
    try {
      final res = await _dio.get('/api/mood/settings');
      return (res.data['enabled'] as bool?) ?? false;
    } catch (_) {
      return false;
    }
  }

  Future<void> setMoodEnabled(bool enabled) async {
    await _dio.put('/api/mood/settings', data: {'enabled': enabled});
  }

  Future<bool> getSelfInterestEnabled() async {
    try {
      final res = await _dio.get('/api/mood/self-interest');
      return (res.data['enabled'] as bool?) ?? false;
    } catch (_) {
      return false;
    }
  }

  Future<void> setSelfInterestEnabled(bool enabled) async {
    await _dio.put('/api/mood/self-interest', data: {'enabled': enabled});
  }

  Future<bool> getSystemManagementEnabled() async {
    try {
      final res = await _dio.get('/api/mood/system-management');
      return (res.data['enabled'] as bool?) ?? false;
    } catch (_) {
      return false;
    }
  }

  Future<void> setSystemManagementEnabled(bool enabled) async {
    await _dio.put('/api/mood/system-management', data: {'enabled': enabled});
  }

  /// Gracefully shuts down the backend.  The backend may restart the process
  /// (exit code 42 triggers run_memo.sh), so do not assume this call returns.
  Future<void> shutdown() async {
    try {
      await _dio.post('/api/shutdown');
    } catch (_) {
      // The server closes mid-request — ignore transport errors.
    }
  }

  // ─── Task Lists ─────────────────────────────────────────────────

  Future<List<TaskListInfo>> listTaskLists() async {
    final res = await _dio.get('/api/tasklists');
    if (res.data is! List) return [];
    return (res.data as List)
        .map((e) => TaskListInfo.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// Creates a task list. When [taskMdPath] is a non-empty path the backend
  /// seeds the list from that Task.md's "- [ ]" items (and mirrors "[x]" back
  /// into the file as items complete); otherwise it uses [items] verbatim.
  Future<TaskList> createTaskList(
    String chatId,
    String title,
    List<String> items, {
    String? taskMdPath,
    String? mode,
  }) async {
    final path = taskMdPath?.trim() ?? '';
    final m = mode?.trim() ?? '';
    final res = await _dio.post(
      '/api/tasklists',
      data: {
        'chat_id': chatId,
        'title': title,
        if (path.isNotEmpty) 'task_md_path': path else 'items': items,
        if (m.isNotEmpty) 'mode': m,
      },
    );
    return TaskList.fromJson(Map<String, dynamic>.from(_guard<Map>(res.data)));
  }

  Future<TaskList> getTaskList(String id) async {
    final res = await _dio.get('/api/tasklists/$id');
    return TaskList.fromJson(Map<String, dynamic>.from(_guard<Map>(res.data)));
  }

  Future<void> deleteTaskList(String id) async {
    await _dio.delete('/api/tasklists/$id');
  }

  Future<void> startTaskList(String id) async {
    await _dio.post('/api/tasklists/$id/start');
  }

  Future<void> stopTaskList(String id) async {
    await _dio.post('/api/tasklists/$id/stop');
  }

  /// Plan.md text for a planner/executor-mode list awaiting approval.
  Future<String> getTaskPlanMd(String id) async {
    final res = await _dio.get('/api/tasklists/$id/plan');
    final m = Map<String, dynamic>.from(_guard<Map>(res.data));
    return (m['plan_md'] as String?) ?? '';
  }

  Future<void> saveTaskPlanMd(String id, String planMd) async {
    await _dio.put('/api/tasklists/$id/plan', data: {'plan_md': planMd});
  }

  Future<void> approveTaskPlan(String id) async {
    await _dio.post('/api/tasklists/$id/approve-plan');
  }

  Future<List<SubagentJob>> listSubagents(String chatId) async {
    final res = await _dio.get('/api/subagents', queryParameters: {'chat_id': chatId});
    return SubagentJob.records(res.data).map(SubagentJob.fromJson)
        .where((j) => j.id.isNotEmpty && j.chatId == chatId).toList();
  }

  Future<void> subagentAction(String id, String chatId, String action,
      {String? prompt}) async {
    await _dio.post('/api/subagents/${Uri.encodeComponent(id)}/$action',
        data: {'chat_id': chatId, 'prompt': ?prompt});
  }

  Future<int> getSubagentParallelism() async {
    final res = await _dio.get('/api/subagents/settings');
    final n = res.data is Map ? res.data['max_parallel'] : null;
    return n is num ? n.toInt().clamp(1, 16) : 3;
  }

  Future<void> setSubagentParallelism(int value) async {
    await _dio.put('/api/subagents/settings', data: {'max_parallel': value});
  }

  Future<Map<String, dynamic>> getTaskLoopSettings() async {
    final res = await _dio.get('/api/taskloop/settings');
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  Future<Map<String, dynamic>> updateTaskLoopSettings(
    Map<String, dynamic> settings,
  ) async {
    final res = await _dio.put('/api/taskloop/settings', data: settings);
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  /// Live view of every executing task list (v4.4.0 Self-Driving loop).
  Future<List<RunningTaskInfo>> listRunningTasks() async {
    final res = await _dio.get('/api/tasks/running');
    if (res.data is! List) return [];
    return (res.data as List)
        .map((e) => RunningTaskInfo.fromJson(e as Map<String, dynamic>))
        .toList();
  }

  /// SSE stream of live Self-Driving task-loop events (v4.6.0 Faz D). Each
  /// item is one enriched event carrying the list's chat_id + progress. The
  /// stream ends when the request is cancelled or the connection drops; the
  /// caller is expected to reconnect.
  Stream<TaskChatEvent> taskEventStream({CancelToken? cancelToken}) async* {
    // Long-lived: never time out on receive (the 25s keepalive keeps it warm).
    // Do NOT touch Dio's global receiveTimeout.
    final lineStream = _sseLines(
      path: '/api/tasks/events',
      method: 'GET',
      cancelToken: cancelToken,
      dioReceiveTimeout: Duration.zero,
    );
    await for (final line in lineStream) {
      if (!line.startsWith('data: ')) continue;
      Map<String, dynamic> data;
      try {
        data = json.decode(line.substring(6)) as Map<String, dynamic>;
      } catch (_) {
        continue;
      }
      yield TaskChatEvent.fromJson(data);
    }
  }

  Future<void> pauseTask(String id) async => _dio.post('/api/tasks/$id/pause');
  Future<void> resumeTask(String id) async => _dio.post('/api/tasks/$id/resume');

  /// Runs the items that failed again; finished ones are left alone.
  Future<void> retryTask(String id) async => _dio.post('/api/tasks/$id/retry');

  /// Queues a user note for the next coder/worker turn of a paused task
  /// (v4.6.0 Faz F — messages typed while a task is paused).
  Future<void> addTaskNote(String id, String text) async =>
      _dio.post('/api/tasks/$id/note', data: {'text': text});
  Future<void> cancelTask(String id) async => _dio.post('/api/tasks/$id/cancel');
  Future<void> skipTaskItem(String id) async => _dio.post('/api/tasks/$id/skip');

  Future<String> injectTask(String id, String text) async {
    final res = await _dio.post('/api/tasks/$id/inject', data: {'text': text});
    final data = res.data;
    if (data is Map && data['reply'] is String) return data['reply'] as String;
    return '';
  }

  /// Returns the backend's listen port (e.g. 8090).
  Future<int> getListenPort() async {
    try {
      final res = await _dio.get('/api/status');
      return (res.data['port'] as num?)?.toInt() ?? 8090;
    } catch (_) {
      return 8090;
    }
  }

  // ─── Mail & Digital Twin (/api/mail/*) ────────────────────────────────────

  Future<List<MailAccount>> getMailAccounts() async {
    final res = await _dio.get('/api/mail/accounts');
    final data = res.data;
    if (data is Map && data['accounts'] is List) {
      return (data['accounts'] as List)
          .whereType<Map>()
          .map((m) => MailAccount.fromJson(Map<String, dynamic>.from(m)))
          .toList();
    }
    return const [];
  }

  /// [deleteMessages] also deletes what the digital twin stored from it.
  Future<void> removeMailAccount(String id, {bool deleteMessages = false}) async {
    await _dio.delete(
      '/api/mail/accounts',
      queryParameters: {'id': id, if (deleteMessages) 'delete_messages': '1'},
    );
  }

  Future<MailServerConfig> autodiscoverMail(String email) async {
    final res = await _dio.get(
      '/api/mail/autodiscover',
      queryParameters: {'email': email},
    );
    return MailServerConfig.fromJson(
      Map<String, dynamic>.from(_guard<Map>(res.data)),
    );
  }

  Future<MailOAuthSession> startMailOAuth(
    String provider, {
    String email = '',
  }) async {
    final res = await _dio.post(
      '/api/mail/oauth/start',
      data: {'provider': provider, 'email': email},
    );
    return MailOAuthSession.fromJson(
      Map<String, dynamic>.from(_guard<Map>(res.data)),
    );
  }

  Future<MailOAuthSession> getMailOAuthStatus(String state) async {
    final res = await _dio.get(
      '/api/mail/oauth/status',
      queryParameters: {'state': state},
    );
    return MailOAuthSession.fromJson(
      Map<String, dynamic>.from(_guard<Map>(res.data)),
    );
  }

  Future<MailAccount> completeManualMailOAuth(
    String state,
    String callbackUrl, {
    String email = '',
  }) async {
    final res = await _dio.post(
      '/api/mail/oauth/manual',
      data: {
        'state': state,
        'callback_url': callbackUrl,
        'email': email,
      },
    );
    final data = Map<String, dynamic>.from(_guard<Map>(res.data));
    final acctMap = data['account'] is Map
        ? Map<String, dynamic>.from(data['account'] as Map)
        : data;
    return MailAccount.fromJson(acctMap);
  }

  Future<MailAccount> connectMailPassword({
    required String email,
    required String password,
    String displayName = '',
    String imapHost = '',
    int imapPort = 993,
    String smtpHost = '',
    int smtpPort = 587,
  }) async {
    final res = await _dio.post(
      '/api/mail/accounts/password',
      data: {
        'email': email,
        'password': password,
        'display_name': displayName,
        'imap_host': imapHost,
        'imap_port': imapPort,
        'smtp_host': smtpHost,
        'smtp_port': smtpPort,
      },
    );
    final data = Map<String, dynamic>.from(_guard<Map>(res.data));
    final acctMap = data['account'] is Map
        ? Map<String, dynamic>.from(data['account'] as Map)
        : data;
    return MailAccount.fromJson(acctMap);
  }

  Future<({int total, List<MailMessageSummary> messages})> getMailInbox(
    String accountId, {
    int limit = 25,
  }) async {
    final res = await _dio.get(
      '/api/mail/inbox',
      queryParameters: {'account_id': accountId, 'limit': limit},
    );
    final data = Map<String, dynamic>.from(_guard<Map>(res.data));
    final total = (data['total'] as num?)?.toInt() ?? 0;
    final list = data['messages'] is List
        ? (data['messages'] as List)
              .whereType<Map>()
              .map((m) => MailMessageSummary.fromJson(Map<String, dynamic>.from(m)))
              .toList()
        : const <MailMessageSummary>[];
    return (total: total, messages: list);
  }

  /// [uid] is the number that stays with a mail; [seqNum] can point at another
  /// one as soon as a mail is deleted somewhere else.
  Future<MailMessageDetail> getMailMessage(String accountId, int seqNum, {int uid = 0}) async {
    final res = await _dio.get(
      '/api/mail/message',
      queryParameters: {'account_id': accountId, 'seq_num': seqNum, if (uid > 0) 'uid': uid},
    );
    return MailMessageDetail.fromJson(
      Map<String, dynamic>.from(_guard<Map>(res.data)),
    );
  }

  /// The bytes of one attachment. Send its part id: names can repeat.
  Future<Uint8List> downloadMailAttachment(
    String accountId,
    int seqNum,
    String part, {
    int uid = 0,
  }) async {
    final res = await _dio.get(
      '/api/mail/attachment',
      queryParameters: {
        'account_id': accountId,
        'seq_num': seqNum,
        if (uid > 0) 'uid': uid,
        'part': part,
      },
      options: Options(responseType: ResponseType.bytes),
    );
    return Uint8List.fromList(_guard<List<int>>(res.data));
  }

  /// A file that Memo hands over in a chat (internal/app/sendfile.go), with its name.
  Future<(String, Uint8List)> downloadSharedFile(String path) async {
    final res = await _dio.get(path, options: Options(responseType: ResponseType.bytes));
    return (
      sharedFileName(res.headers.value('content-disposition') ?? ''),
      Uint8List.fromList(_guard<List<int>>(res.data)),
    );
  }

  Future<List<MailMessageSummary>> searchMail(
    String accountId,
    String query, {
    int limit = 25,
  }) async {
    final res = await _dio.get(
      '/api/mail/search',
      queryParameters: {
        'account_id': accountId,
        'q': query,
        'limit': limit,
      },
    );
    final data = Map<String, dynamic>.from(_guard<Map>(res.data));
    if (data['messages'] is List) {
      return (data['messages'] as List)
          .whereType<Map>()
          .map((m) => MailMessageSummary.fromJson(Map<String, dynamic>.from(m)))
          .toList();
    }
    return const [];
  }

  Future<void> sendMail({
    required String accountId,
    required List<String> to,
    List<String> cc = const [],
    required String subject,
    required String body,
    String inReplyTo = '',
  }) async {
    await _dio.post(
      '/api/mail/send',
      data: {
        'account_id': accountId,
        'to': to,
        'cc': cc,
        'subject': subject,
        'body': body,
        'in_reply_to': inReplyTo,
      },
      // Delivery and the copy in the Sent folder can take a while. Giving up here
      // would leave the person not knowing whether the mail went out.
      options: Options(receiveTimeout: const Duration(minutes: 4)),
    );
  }

  Future<String> saveMailDraft({
    required String accountId,
    required List<String> to,
    List<String> cc = const [],
    required String subject,
    required String body,
    String inReplyTo = '',
  }) async {
    final res = await _dio.post(
      '/api/mail/draft',
      data: {
        'account_id': accountId,
        'to': to,
        'cc': cc,
        'subject': subject,
        'body': body,
        'in_reply_to': inReplyTo,
      },
    );
    final data = res.data;
    if (data is Map && data['mailbox'] is String) {
      return data['mailbox'] as String;
    }
    return 'Drafts';
  }

  Future<MailWatcherStats> syncMailNow() async {
    final res = await _dio.post('/api/mail/sync');
    final data = res.data;
    if (data is Map && data['stats'] is Map) {
      return MailWatcherStats.fromJson(
        Map<String, dynamic>.from(data['stats'] as Map),
      );
    }
    return const MailWatcherStats();
  }

  Future<MailSecurityReport> checkMailSecurity(String text) async {
    final res = await _dio.post('/api/mail/security/check', data: {'text': text});
    return MailSecurityReport.fromJson(Map<String,dynamic>.from(_guard<Map>(res.data)));
  }

  Future<MailWatcherStats> getMailStats() async {
    final res = await _dio.get('/api/mail/stats');
    return MailWatcherStats.fromJson(
      Map<String, dynamic>.from(_guard<Map>(res.data)),
    );
  }
  Future<Map<String, dynamic>> getTwinActivity() async {
    final res = await _dio.get('/api/twin/activity');
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  Future<TwinState> getTwinState() async {
    final res = await _dio.get('/api/twin/state');
    return TwinState.fromJson(Map<String, dynamic>.from(_guard<Map>(res.data)));
  }

  /// The unread briefing or meeting note and the promises that are due.
  Future<Map<String, dynamic>> getTwinReminders() async {
    final res = await _dio.get('/api/twin/reminders');
    return Map<String, dynamic>.from(_guard<Map>(res.data));
  }

  Future<dynamic> callTwin(String operation, Map<String, dynamic> args) async {
    final res = await _dio.post('/api/twin/$operation', data: args);
    return res.data;
  }

}
