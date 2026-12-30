import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import 'config/app_config.dart';
import 'network/api_client.dart';
import 'notifications/push_service.dart';
import 'security/biometric_service.dart';
import 'storage/secure_storage.dart';

final appConfigProvider = Provider<AppConfig>((_) => AppConfig.fromEnvironment());

final tokenStoreProvider = Provider<SecureTokenStore>((_) => FlutterSecureTokenStore());

final biometricServiceProvider = Provider<BiometricAuthService>((_) => LocalBiometricAuthService());

final pushServiceProvider = Provider<PushNotificationService>((_) => LocalPushNotificationService());

final dioProvider = Provider<Dio>((ref) {
  final cfg = ref.watch(appConfigProvider);
  return Dio(
    BaseOptions(
      baseUrl: cfg.apiBaseUrl,
      connectTimeout: const Duration(seconds: 10),
      receiveTimeout: const Duration(seconds: 15),
      sendTimeout: const Duration(seconds: 15),
      headers: const {'Content-Type': 'application/json', 'Accept': 'application/json'},
    ),
  );
});

final apiClientProvider = Provider<ApiClient>((ref) {
  return ApiClient(
    dio: ref.watch(dioProvider),
    tokenStore: ref.watch(tokenStoreProvider),
  );
});
