import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/friendly_error.dart';
import 'package:memo_flutter/core/l10n.dart';

void main() {
  setUp(() => L10n.setLocale(MemoLocale.tr));

  test('a sentence the backend worded is shown as it is', () {
    const error = WordedException('Bu model için yeterli boş bellek yok.', code: 'out_of_memory');
    expect(FriendlyError.describe(error), 'Bu model için yeterli boş bellek yok.');
    expect(FriendlyError.describeGeneric(error), 'Bu model için yeterli boş bellek yok.');
  });

  test('a worded backend response is shown as it is, any other text is not', () {
    DioException failure(Map<String, List<String>> headers) {
      final options = RequestOptions(path: '/api/models/files');
      return DioException(
        requestOptions: options,
        type: DioExceptionType.badResponse,
        response: Response(
          requestOptions: options,
          statusCode: 502,
          data: 'İnternetini kontrol et.\n',
          headers: Headers.fromMap(headers),
        ),
      );
    }

    final worded = failure({wordedErrorHeader: ['download_offline']});
    expect(FriendlyError.describe(worded), 'İnternetini kontrol et.');
    expect(FriendlyError.describeGeneric(worded), 'İnternetini kontrol et.');
    expect(
      FriendlyError.describeGeneric(failure({})),
      L10n.t('friendly_error_with_detail', {'detail': 'İnternetini kontrol et.'}),
    );
  });

  group('FriendlyError.describeGeneric', () {
    test('network-type DioExceptions collapse to one plain sentence, never the raw dump', () {
      final req = RequestOptions(path: '/x');
      for (final type in [
        DioExceptionType.connectionError,
        DioExceptionType.connectionTimeout,
        DioExceptionType.receiveTimeout,
        DioExceptionType.sendTimeout,
      ]) {
        final msg = FriendlyError.describeGeneric(DioException(
          requestOptions: req,
          type: type,
          error: 'SocketException: Connection refused (OS Error: Connection refused, errno = 111)',
        ));
        expect(msg, L10n.t('friendly_error_network'));
        expect(msg.contains('SocketException'), isFalse);
        expect(msg.contains('errno'), isFalse);
      }
    });

    test('unwraps a backend JSON error body for a real (non-network) response', () {
      final req = RequestOptions(path: '/x');
      final res = Response(
        requestOptions: req,
        statusCode: 400,
        data: {
          'error': {'message': 'model dosyası bulunamadı'}
        },
      );
      final msg = FriendlyError.describeGeneric(
        DioException(requestOptions: req, type: DioExceptionType.badResponse, response: res),
      );
      expect(msg, 'model dosyası bulunamadı');
    });

    DioException answer(Object? body, {int status = 500}) {
      final req = RequestOptions(path: '/x');
      return DioException(
        requestOptions: req,
        type: DioExceptionType.badResponse,
        response: Response(requestOptions: req, statusCode: status, data: body),
      );
    }

    test('falls back to the generic message when the body says nothing a person can read', () {
      for (final body in [null, '', <String, dynamic>{}, '<html>502</html>', 'panic:\ngoroutine 1']) {
        expect(
          FriendlyError.describeGeneric(answer(body)),
          L10n.t('friendly_error_generic'),
          reason: '$body',
        );
      }
    });

    test('a plain-text answer follows the generic sentence instead of being dropped', () {
      expect(
        FriendlyError.describeGeneric(answer('no space left on device\n')),
        L10n.t('friendly_error_with_detail', {'detail': 'no space left on device'}),
      );
      final long = FriendlyError.describeGeneric(answer('x' * 500));
      expect(long.length, lessThan(250));
    });

    test('a known backend code gets its own sentence in both languages', () {
      final err = answer({
        'error': 'backup password incorrect or archive damaged: cipher: message authentication failed',
        'code': 'backup_password_wrong',
      }, status: 400);
      for (final locale in MemoLocale.values) {
        L10n.setLocale(locale);
        final msg = FriendlyError.describeGeneric(err);
        expect(msg, L10n.t('friendly_error_backup_password_wrong'));
        expect(msg.contains('cipher'), isFalse);
      }
      expect(FriendlyError.codeOf(err), 'backup_password_wrong');
    });

    test('an unknown code still shows the message that came with it', () {
      expect(
        FriendlyError.describeGeneric(answer({'error': 'made up', 'code': 'from_a_newer_backend'})),
        'made up',
      );
    });

    test('the answer to a download arrives as bytes and is read the same way', () {
      final body = utf8.encode('{"error":"too big","code":"backup_too_large"}');
      expect(
        FriendlyError.describeGeneric(answer(body)),
        L10n.t('friendly_error_backup_too_large'),
      );
    });

    test('refusals that come from every endpoint are explained', () {
      expect(
        FriendlyError.describeGeneric(answer('forbidden: admin only\n', status: 403)),
        L10n.t('friendly_error_admin_only'),
      );
      expect(FriendlyError.codeOf(Exception('forbidden: admin only')), isNull);
    });

    test('strips the mechanical "Exception: " prefix off a hand-thrown error', () {
      expect(
        FriendlyError.describeGeneric(Exception('Sağlayıcı test edilemedi')),
        'Sağlayıcı test edilemedi',
      );
    });

    test('strips StateError\'s own "Bad state: " prefix too', () {
      expect(FriendlyError.describeGeneric(StateError('kötü durum')), 'kötü durum');
    });

    // Reported live: a Router (internal/provider/router.go) fallback error
    // — "all providers failed: [opencode-zen] provider rate limited: Rate
    // limit exceeded. Please try again later." — reached the send-message
    // SnackBar completely verbatim, reading as an internal error dump for
    // what's actually just the external provider throttling, not a Memo
    // bug.
    test('a provider rate-limit error (plain-exception path) is replaced with a friendly message', () {
      final msg = FriendlyError.describeGeneric(Exception(
          'all providers failed: [opencode-zen] provider rate limited: Rate limit exceeded. Please try again later.'));
      expect(msg, L10n.t('friendly_error_provider_rate_limited'));
      expect(msg.contains('opencode-zen'), isFalse);
      expect(msg.contains('all providers failed'), isFalse);
    });

    test('a provider rate-limit error (Dio badResponse path) is also replaced', () {
      final req = RequestOptions(path: '/x');
      final res = Response(
        requestOptions: req,
        statusCode: 429,
        data: {'error': 'provider rate limited: Rate limit exceeded'},
      );
      final msg = FriendlyError.describeGeneric(
        DioException(requestOptions: req, type: DioExceptionType.badResponse, response: res),
      );
      expect(msg, L10n.t('friendly_error_provider_rate_limited'));
    });

    // Reported live: a small local model's context window overflowed on an
    // ordinary message once accumulated memory/history grew large enough —
    // internal/api's extractErrorMessage strips llama-server's raw JSON down
    // to one sentence ("request (N tokens) exceeds the available context
    // size (M tokens), try increasing it"), but that sentence is still
    // technical, not something a non-technical user can act on.
    test('a context-overflow error (plain-exception path) is replaced with a friendly message', () {
      final msg = FriendlyError.describeGeneric(Exception(
          'api.Stream: status 400: request (18147 tokens) exceeds the available context size (4096 tokens), try increasing it'));
      expect(msg, L10n.t('friendly_error_context_overflow'));
      expect(msg.contains('18147'), isFalse);
    });

    test('a context-overflow error (Dio badResponse path) is also replaced', () {
      final req = RequestOptions(path: '/x');
      final res = Response(
        requestOptions: req,
        statusCode: 400,
        data: {
          'error': {
            'code': 400,
            'message': 'request (18147 tokens) exceeds the available context size (4096 tokens), try increasing it',
            'type': 'exceed_context_size_error',
          },
        },
      );
      final msg = FriendlyError.describeGeneric(
        DioException(requestOptions: req, type: DioExceptionType.badResponse, response: res),
      );
      expect(msg, L10n.t('friendly_error_context_overflow'));
    });
  });

  group('FriendlyError.describe (model start failures)', () {
    test('a permission error is never blamed on RAM', () {
      final msg = FriendlyError.describe(Exception(
          'llama: start failed: fork/exec /home/bugraa/.memo/binaries/linux/cpu/llama-server: permission denied'));
      expect(msg, L10n.t('friendly_error_model_permission'));
      expect(msg.contains('bellek'), isFalse);
    });

    test('a spawn failure that is not a permission problem is reported neutrally', () {
      final msg = FriendlyError.describe(Exception(
          'llama: start failed: exec: "llama-server": executable file not found in \$PATH'));
      expect(msg, L10n.t('friendly_error_model_spawn'));
      expect(msg.contains('bellek'), isFalse);
    });

    test('a server that ran but never became ready keeps the memory hint', () {
      final msg = FriendlyError.describe(
          Exception('llama: server failed to become ready within 120s'));
      expect(msg, L10n.t('friendly_error_model_start'));
    });
  });
}
