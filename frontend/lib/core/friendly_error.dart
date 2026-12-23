import 'dart:convert';

import 'package:dio/dio.dart';

import 'l10n.dart';

/// Header with the stable code of an error whose text is already a sentence for
/// the person (internal/webserver, writeWordedError).
const wordedErrorHeader = 'x-memo-error-code';

/// An error the backend has already put into words for the person, in the
/// interface language: shown as it is.
class WordedException implements Exception {
  final String message;
  final String code;
  const WordedException(this.message, {this.code = ''});

  @override
  String toString() => message;
}

/// Turns a raw exception (Dio network error, or a Go backend error string
/// like "llama: server failed to become ready within 120s") into a short,
/// plain-language message. Mirrors the Go backend's own
/// `provider.ExtractErrorMessage` (unwraps a raw error into something a user
/// can act on) but one level up: this recognizes the handful of failure
/// shapes that actually reach the Flutter UI and replaces them outright,
/// the same way BUG-L4's "model/provider değişti" substitution already does
/// in the backend — a non-technical user can't do anything with a raw Dio
/// message or a Go error string, so there's no value in showing it.
class FriendlyError {
  static String describe(Object error) {
    if (error is WordedException) return error.message;
    if (error is DioException) {
      final worded = _wordedText(error);
      if (worded != null) return worded;
      switch (error.type) {
        case DioExceptionType.connectionTimeout:
        case DioExceptionType.receiveTimeout:
        case DioExceptionType.sendTimeout:
        case DioExceptionType.connectionError:
          return L10n.t('friendly_error_network');
        default:
          break;
      }
    }

    final raw = error.toString().toLowerCase();

    if (raw.contains('permission denied')) {
      return L10n.t('friendly_error_model_permission');
    }
    if (raw.contains('start failed')) {
      return L10n.t('friendly_error_model_spawn');
    }
    if (raw.contains('failed to become ready') ||
        raw.contains('server process exited')) {
      return L10n.t('friendly_error_model_start');
    }
    if (raw.contains('out of memory') ||
        raw.contains('out-of-memory') ||
        raw.contains('killed')) {
      return L10n.t('friendly_error_oom');
    }
    if (raw.contains('download status') ||
        raw.contains('socketexception') ||
        raw.contains('no downloadable file') ||
        raw.contains('no space left')) {
      return L10n.t('friendly_error_download');
    }
    return L10n.t('friendly_error_generic');
  }

  /// General-purpose sibling of [describe] for everywhere else in the app
  /// (agent, WhatsApp, swarm, backup, settings tabs, ...) that isn't one of
  /// [describe]'s three model-loading callers. Same safe, type-based
  /// network-error classification, but deliberately without [describe]'s
  /// keyword heuristics: "killed"/"socketexception"/etc. as bare substrings
  /// were tuned for llama.cpp process-lifecycle errors specifically, and
  /// would misclassify an unrelated error elsewhere that happens to mention
  /// one of those words for its own reasons (e.g. "permission killed" in an
  /// agent context has nothing to do with running out of RAM).
  static String describeGeneric(Object error) {
    if (error is WordedException) return error.message;
    if (error is DioException) {
      final worded = _wordedText(error);
      if (worded != null) return worded;
      switch (error.type) {
        case DioExceptionType.connectionTimeout:
        case DioExceptionType.receiveTimeout:
        case DioExceptionType.sendTimeout:
        case DioExceptionType.connectionError:
          return L10n.t('friendly_error_network');
        case DioExceptionType.badResponse:
          return _describeResponse(_decodeBody(error.response?.data));
        case DioExceptionType.cancel:
        case DioExceptionType.badCertificate:
        case DioExceptionType.transformTimeout:
        case DioExceptionType.unknown:
          return L10n.t('friendly_error_generic');
      }
    }
    final stripped = _stripExceptionPrefix(error.toString());
    return _classifyProviderMessage(stripped) ?? stripped;
  }

  /// The code of a backend error answer ({"error": ..., "code": ...}, see
  /// internal/apierr on the Go side), or null. For a caller that offers a way
  /// on for one certain case instead of only showing the sentence.
  static String? codeOf(Object error) {
    if (error is! DioException) return null;
    final data = _decodeBody(error.response?.data);
    final code = data is Map ? data['code'] : null;
    return code is String && code.isNotEmpty ? code : null;
  }

  /// The sentence for a backend error [code], or null for an unknown one.
  static String? describeCode(String? code) {
    final key = _codeKeys[code];
    return key == null ? null : L10n.t(key);
  }

  /// Backend codes (internal/apierr) the app has its own sentence for.
  static const _codeKeys = {
    'backup_password_wrong': 'friendly_error_backup_password_wrong',
    'backup_password_short': 'friendly_error_backup_password_short',
    'backup_invalid': 'friendly_error_backup_invalid',
    'backup_too_large': 'friendly_error_backup_too_large',
    'backup_not_found': 'friendly_error_backup_not_found',
    'backup_other_computer': 'friendly_error_backup_other_computer',
    'safety_copy_failed': 'friendly_error_safety_copy_failed',
    'wipe_incomplete': 'friendly_error_wipe_incomplete',
    'sync_not_configured': 'friendly_error_sync_not_configured',
    'sync_login_expired': 'friendly_error_sync_login_expired',
    'sync_drive_full': 'friendly_error_sync_drive_full',
    'sync_offline': 'friendly_error_sync_offline',
    'sync_no_backup': 'friendly_error_sync_no_backup',
    'sync_busy': 'friendly_error_sync_busy',
    'login_required_for_tunnel': 'friendly_error_login_required_for_tunnel',
    'username_required': 'friendly_error_username_required',
    'password_required': 'friendly_error_password_required',
    'password_wrong': 'friendly_error_password_wrong',
    'password_too_short': 'friendly_error_password_too_short',
    'setup_code_required': 'friendly_error_setup_code_required',
    'setup_code_wrong': 'friendly_error_setup_code_wrong',
    'account_exists': 'friendly_error_account_exists',
    'account_not_found': 'friendly_error_account_not_found',
    'last_admin': 'accounts_delete_last_admin_error',
    'setup_done': 'friendly_error_setup_done',
    'session_required': 'friendly_error_session_required',
    'not_admin': 'friendly_error_admin_only',
    'port_in_use': 'friendly_error_port_in_use',
  };

  /// Plain texts the backend answers with from many places, without a code.
  static const _plainTextKeys = {
    'forbidden: admin only': 'friendly_error_admin_only',
    'forbidden: missing permission': 'friendly_error_no_permission',
    'unauthorized: missing or invalid credential': 'friendly_error_signed_out',
    'too many failed attempts': 'friendly_error_too_many_attempts',
  };

  static const _maxDetail = 160;

  /// What an error answer of the backend means to the person: the sentence for
  /// its code, else the message it carries. A plain-text body (Go's
  /// http.Error) is technical English, so it only follows the general
  /// sentence as a detail — but it is no longer thrown away: "try again" alone
  /// never helped anyone with a full disk or a wrong password.
  static String _describeResponse(Object? data) {
    if (data is Map) {
      final known = describeCode(data['code'] is String ? data['code'] as String : null);
      if (known != null) return known;
      final msg = _messageFromResponseBody(data);
      if (msg != null) return _classifyProviderMessage(msg) ?? msg;
      return L10n.t('friendly_error_generic');
    }
    if (data is! String) return L10n.t('friendly_error_generic');
    final text = data.trim();
    final key = _plainTextKeys[text];
    if (key != null) return L10n.t(key);
    if (text.isEmpty || text.contains('\n') || text.startsWith('<')) {
      return L10n.t('friendly_error_generic');
    }
    final provider = _classifyProviderMessage(text);
    if (provider != null) return provider;
    final detail = text.length > _maxDetail
        ? '${text.substring(0, _maxDetail)}…'
        : text;
    return L10n.t('friendly_error_with_detail', {'detail': detail});
  }

  /// A request that expects bytes (a backup download) gets its error answer
  /// as bytes too, and an answer without a JSON content type as text.
  static Object? _decodeBody(Object? data) {
    var body = data;
    if (body is List<int>) body = utf8.decode(body, allowMalformed: true);
    if (body is String && body.trimLeft().startsWith('{')) {
      try {
        return jsonDecode(body);
      } on FormatException {
        return body;
      }
    }
    return body;
  }

  /// The sentence the backend wrote for the person, null when the response does
  /// not carry one (see [wordedErrorHeader]).
  static String? _wordedText(DioException error) {
    final response = error.response;
    final data = response?.data;
    if (data is! String || data.trim().isEmpty) return null;
    if ((response?.headers.value(wordedErrorHeader) ?? '').isEmpty) return null;
    return data.trim();
  }

  /// Recognizes the handful of raw external-provider failure shapes that
  /// otherwise leak straight through describeGeneric's fallback (unlike
  /// describe() above, describeGeneric has no keyword heuristics of its own
  /// — see that method's doc comment for why). Reported live: a Router
  /// (internal/provider/router.go) "all providers failed: [opencode-zen]
  /// provider rate limited: Rate limit exceeded. Please try again later."
  /// error reached the send-message SnackBar completely verbatim — a
  /// legitimate, expected condition (the provider is throttling, not a
  /// Memo bug) read as a cryptic internal error dump, making the app look
  /// broken for something outside its control. Returns null (caller keeps
  /// showing the original message) for anything not recognized here.
  static String? _classifyProviderMessage(String message) {
    final lower = message.toLowerCase();
    if (lower.contains('rate limit')) {
      return L10n.t('friendly_error_provider_rate_limited');
    }
    // Reported live: a local model's context window (e.g. a compact 4K-ctx
    // GGUF) overflowed on an ordinary message once accumulated memory/
    // history grew large enough — internal/api's extractErrorMessage
    // already strips llama-server's raw JSON down to this one sentence,
    // but "request (N tokens) exceeds the available context size (M
    // tokens), try increasing it" is still a technical sentence, not
    // something a non-technical user can act on.
    if (lower.contains('exceeds the available context size') ||
        lower.contains('exceed_context_size')) {
      return L10n.t('friendly_error_context_overflow');
    }
    return null;
  }

  /// Unwraps the `{"error": "..."}` / `{"error": {"message": "..."}}` /
  /// `{"message": "..."}` shapes Memo's own backend error responses use
  /// (see internal/provider.ExtractErrorMessage on the Go side) so a
  /// genuine backend-reported failure still surfaces its actual message
  /// instead of a bare status code or nothing at all.
  static String? _messageFromResponseBody(Object? data) {
    if (data is Map) {
      final err = data['error'];
      if (err is String && err.isNotEmpty) return err;
      if (err is Map) {
        final msg = err['message'];
        if (msg is String && msg.isNotEmpty) return msg;
      }
      final msg = data['message'];
      if (msg is String && msg.isNotEmpty) return msg;
    }
    return null;
  }

  /// `Exception('some message').toString()` is `'Exception: some message'`
  /// — most non-Dio throws in this codebase are hand-written with an
  /// already-clean message, so stripping the mechanical type prefix is
  /// enough to make them read as prose instead of leaking a type name.
  static String _stripExceptionPrefix(String text) {
    // Dart's built-in Error/Exception types each format their own
    // toString() differently — Exception/FormatException prefix with their
    // own type name, but StateError's is "Bad state: ..." (its actual
    // wording, not "StateError: ...").
    const prefixes = ['Exception: ', 'FormatException: ', 'Bad state: '];
    for (final prefix in prefixes) {
      if (text.startsWith(prefix)) return text.substring(prefix.length);
    }
    return text;
  }
}
