import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nusantara_finance_mobile/core/network/api_client.dart';
import 'package:nusantara_finance_mobile/core/storage/secure_storage.dart';

class _StubAdapter implements HttpClientAdapter {
  int meCalls = 0;
  int refreshCalls = 0;

  @override
  Future<ResponseBody> fetch(RequestOptions options, Stream<Uint8List>? requestStream, Future<void>? cancelFuture) async {
    if (options.path == '/api/v1/identity/refresh') {
      refreshCalls++;
      return ResponseBody.fromString(
        jsonEncode({
          'data': {'accessToken': 'new-access', 'refreshToken': 'new-refresh', 'sessionId': 'sess-1'},
        }),
        200,
        headers: {Headers.contentTypeHeader: ['application/json']},
      );
    }
    if (options.path == '/api/v1/identity/me') {
      meCalls++;
      if (options.headers['Authorization'] == 'Bearer expired-access') {
        return ResponseBody.fromString(
          jsonEncode({'error': {'code': 'UNAUTHENTICATED', 'message': 'Expired'}}),
          401,
          headers: {Headers.contentTypeHeader: ['application/json']},
        );
      }
      return ResponseBody.fromString(
        jsonEncode({'data': {'id': 'u-1', 'email': 'user@nusantara.test', 'status': 'active', 'mfaEnabled': false}}),
        200,
        headers: {Headers.contentTypeHeader: ['application/json']},
      );
    }
    return ResponseBody.fromString('{}', 404);
  }

  @override
  void close({bool force = false}) {}
}

void main() {
  test('refreshes expired token on 401 and replays request transparently', () async {
    final store = InMemoryTokenStore();
    await store.saveTokens(const StoredTokens(accessToken: 'expired-access', refreshToken: 'old-refresh'));

    final adapter = _StubAdapter();
    final dio = Dio(BaseOptions(baseUrl: 'http://localhost:18080'))..httpClientAdapter = adapter;
    final client = ApiClient(dio: dio, tokenStore: store);

    final me = await client.get('/api/v1/identity/me') as Map<String, dynamic>;
    expect(me['email'], 'user@nusantara.test');
    expect(adapter.refreshCalls, 1);
    expect(adapter.meCalls, 2);

    final saved = await store.readTokens();
    expect(saved?.accessToken, 'new-access');
    expect(saved?.refreshToken, 'new-refresh');
  });
}
