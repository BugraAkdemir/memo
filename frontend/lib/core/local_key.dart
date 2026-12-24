import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart' show visibleForTesting;
import 'package:web_socket_channel/web_socket_channel.dart';

import 'backend_url.dart' show isThisDeviceUrl;
import 'local_key_stub.dart' if (dart.library.io) 'local_key_io.dart' as platform;

/// The key to Memo's address on a computer where Memo answers only the programs that
/// belong to it, see internal/localkey. Empty anywhere else.
///
/// Memo makes a new one at every start. So nobody keeps it: it is read for each
/// request, and once more after a refusal.
String readLocalKey() => (debugReadLocalKey ?? platform.readLocalKey)();

@visibleForTesting
String Function()? debugReadLocalKey;

/// What a request to [url] has to carry. The key is for no other computer.
Map<String, String> localKeyHeaders(String url) {
  final key = isThisDeviceUrl(url) ? readLocalKey() : '';
  return key.isEmpty ? const {} : {'Authorization': 'Bearer $key'};
}

WebSocketChannel connectWithLocalKey(Uri uri) =>
    platform.connectWebSocket(uri, localKeyHeaders(uri.toString()));

/// Lets a client show the key, if it talks to this computer. To any other its requests
/// stay as they are.
void addLocalKey(Dio dio) {
  if (isThisDeviceUrl(dio.options.baseUrl)) dio.interceptors.add(_LocalKeyInterceptor(dio));
}

class _LocalKeyInterceptor extends Interceptor {
  _LocalKeyInterceptor(this._dio);

  final Dio _dio;
  static const _askedAgain = 'local_key_asked_again';

  @override
  void onRequest(RequestOptions options, RequestInterceptorHandler handler) {
    options.headers.addAll(localKeyHeaders(options.uri.toString()));
    handler.next(options);
  }

  @override
  Future<void> onError(DioException err, ErrorInterceptorHandler handler) async {
    final options = err.requestOptions;
    final key = localKeyHeaders(options.uri.toString())['Authorization'];
    if (err.response?.statusCode != 401 ||
        key == null ||
        key == options.headers['Authorization'] ||
        options.extra[_askedAgain] == true ||
        options.data is FormData || // can be sent only once
        options.data is Stream) {
      return handler.next(err);
    }
    options.extra[_askedAgain] = true;
    try {
      handler.resolve(await _dio.fetch<dynamic>(options));
    } on DioException catch (e) {
      handler.next(e);
    }
  }
}
