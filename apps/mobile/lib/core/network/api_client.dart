import 'dart:async';

import 'package:dio/dio.dart';
import 'package:uuid/uuid.dart';

import '../storage/secure_storage.dart';

class ApiException implements Exception {
  const ApiException({
    required this.code,
    required this.message,
    this.statusCode,
    this.isNetworkError = false,
    this.isAmbiguousTimeout = false,
  });

  final String code;
  final String message;
  final int? statusCode;
  final bool isNetworkError;
  final bool isAmbiguousTimeout;

  @override
  String toString() => 'ApiException($code, status=$statusCode): $message';
}

/// Dio HTTP client with:
/// - Bearer access token injection from SecureTokenStore
/// - Single-flight 401 token refresh (`POST /api/v1/identity/refresh`) & replay
/// - Nusantara Finance response envelope unwrapping
/// - Idempotency-Key generation for financial mutations
class ApiClient {
  ApiClient({
    required Dio dio,
    required SecureTokenStore tokenStore,
    this.onSessionExpired,
  })  : _dio = dio,
        _tokenStore = tokenStore {
    _dio.interceptors.add(
      InterceptorsWrapper(
        onRequest: _onRequest,
        onError: _onError,
      ),
    );
  }

  final Dio _dio;
  final SecureTokenStore _tokenStore;
  final void Function()? onSessionExpired;
  final Uuid _uuid = const Uuid();

  Completer<StoredTokens?>? _refreshInFlight;

  Future<void> _onRequest(RequestOptions options, RequestInterceptorHandler handler) async {
    final skipAuth = options.extra['skipAuth'] == true;
    if (!skipAuth) {
      final tokens = await _tokenStore.readTokens();
      if (tokens != null && tokens.accessToken.isNotEmpty) {
        options.headers['Authorization'] = 'Bearer ${tokens.accessToken}';
      }
    }
    handler.next(options);
  }

  Future<void> _onError(DioException err, ErrorInterceptorHandler handler) async {
    final status = err.response?.statusCode;
    final alreadyRetried = err.requestOptions.extra['retried'] == true;
    final skipAuth = err.requestOptions.extra['skipAuth'] == true;

    if (status == 401 && !alreadyRetried && !skipAuth) {
      final refreshed = await _refreshTokensSingleFlight();
      if (refreshed != null) {
        final req = err.requestOptions;
        req.extra['retried'] = true;
        req.headers['Authorization'] = 'Bearer ${refreshed.accessToken}';
        try {
          final response = await _dio.fetch<dynamic>(req);
          handler.resolve(response);
          return;
        } on DioException catch (replayErr) {
          handler.next(replayErr);
          return;
        }
      } else {
        await _tokenStore.clearTokens();
        onSessionExpired?.call();
      }
    }
    handler.next(err);
  }

  Future<StoredTokens?> _refreshTokensSingleFlight() async {
    if (_refreshInFlight != null) {
      return _refreshInFlight!.future;
    }
    final completer = Completer<StoredTokens?>();
    _refreshInFlight = completer;

    try {
      final existing = await _tokenStore.readTokens();
      if (existing == null || existing.refreshToken.isEmpty) {
        completer.complete(null);
        return null;
      }
      final resp = await _dio.post<Map<String, dynamic>>(
        '/api/v1/identity/refresh',
        data: {'refreshToken': existing.refreshToken},
        options: Options(extra: const {'skipAuth': true}),
      );
      final data = _unwrapDataMap(resp.data);
      final access = data['accessToken'] as String?;
      final refresh = data['refreshToken'] as String?;
      if (access == null || refresh == null) {
        completer.complete(null);
        return null;
      }
      final updated = StoredTokens(
        accessToken: access,
        refreshToken: refresh,
        sessionId: data['sessionId'] as String? ?? existing.sessionId,
      );
      await _tokenStore.saveTokens(updated);
      completer.complete(updated);
      return updated;
    } catch (_) {
      completer.complete(null);
      return null;
    } finally {
      _refreshInFlight = null;
    }
  }

  String newIdempotencyKey() => _uuid.v4();

  Future<dynamic> get(String path, {Map<String, dynamic>? query}) async {
    try {
      final resp = await _dio.get<Map<String, dynamic>>(path, queryParameters: query);
      return _unwrap(resp.data);
    } on DioException catch (e) {
      throw _mapError(e);
    }
  }

  Future<dynamic> post(
    String path, {
    Object? data,
    String? idempotencyKey,
    bool skipAuth = false,
  }) async {
    try {
      final headers = <String, dynamic>{};
      if (idempotencyKey != null && idempotencyKey.isNotEmpty) {
        headers['Idempotency-Key'] = idempotencyKey;
      }
      final resp = await _dio.post<Map<String, dynamic>>(
        path,
        data: data,
        options: Options(
          headers: headers,
          extra: {'skipAuth': skipAuth},
        ),
      );
      return _unwrap(resp.data);
    } on DioException catch (e) {
      throw _mapError(e);
    }
  }

  dynamic _unwrap(Map<String, dynamic>? envelope) {
    if (envelope == null) return null;
    if (envelope.containsKey('data')) return envelope['data'];
    return envelope;
  }

  Map<String, dynamic> _unwrapDataMap(Map<String, dynamic>? envelope) {
    final data = _unwrap(envelope);
    if (data is Map<String, dynamic>) return data;
    return <String, dynamic>{};
  }

  ApiException _mapError(DioException e) {
    if (e.type == DioExceptionType.connectionTimeout ||
        e.type == DioExceptionType.receiveTimeout ||
        e.type == DioExceptionType.sendTimeout) {
      // Financial safety: timeouts are AMBIGUOUS (UNKNOWN), never assumed successful or failed.
      return const ApiException(
        code: 'NETWORK_TIMEOUT',
        message: 'Connection timed out. Please check Transaction History before retrying.',
        isNetworkError: true,
        isAmbiguousTimeout: true,
      );
    }
    if (e.type == DioExceptionType.connectionError) {
      return const ApiException(
        code: 'OFFLINE',
        message: 'You appear to be offline. Please reconnect to continue.',
        isNetworkError: true,
      );
    }
    final body = e.response?.data;
    if (body is Map<String, dynamic> && body['error'] is Map<String, dynamic>) {
      final errMap = body['error'] as Map<String, dynamic>;
      return ApiException(
        code: (errMap['code'] as String?) ?? 'API_ERROR',
        message: (errMap['message'] as String?) ?? 'Request could not be completed.',
        statusCode: e.response?.statusCode,
      );
    }
    return ApiException(
      code: 'HTTP_${e.response?.statusCode ?? 0}',
      message: 'Unexpected server response. Please try again.',
      statusCode: e.response?.statusCode,
    );
  }
}
