import 'package:flutter_secure_storage/flutter_secure_storage.dart';

class StoredTokens {
  const StoredTokens({
    required this.accessToken,
    required this.refreshToken,
    this.sessionId,
  });

  final String accessToken;
  final String refreshToken;
  final String? sessionId;
}

/// Abstract secure token storage so production uses Keychain/Keystore
/// (flutter_secure_storage) and tests can inject an isolated in-memory store.
abstract class SecureTokenStore {
  Future<StoredTokens?> readTokens();
  Future<void> saveTokens(StoredTokens tokens);
  Future<void> clearTokens();
  Future<bool> isBiometricEnabled();
  Future<void> setBiometricEnabled(bool enabled);
  Future<bool> isOnboardingComplete();
  Future<void> setOnboardingComplete();
}

class FlutterSecureTokenStore implements SecureTokenStore {
  FlutterSecureTokenStore({FlutterSecureStorage? storage})
      : _storage = storage ??
            const FlutterSecureStorage(
              aOptions: AndroidOptions(encryptedSharedPreferences: true),
              iOptions: IOSOptions(accessibility: KeychainAccessibility.first_unlock_this_device),
            );

  static const _kAccess = 'nf_access_token';
  static const _kRefresh = 'nf_refresh_token';
  static const _kSession = 'nf_session_id';
  static const _kBiometric = 'nf_biometric_enabled';
  static const _kOnboarded = 'nf_onboarding_complete';

  final FlutterSecureStorage _storage;

  @override
  Future<StoredTokens?> readTokens() async {
    final access = await _storage.read(key: _kAccess);
    final refresh = await _storage.read(key: _kRefresh);
    if (access == null || access.isEmpty || refresh == null || refresh.isEmpty) {
      return null;
    }
    final session = await _storage.read(key: _kSession);
    return StoredTokens(accessToken: access, refreshToken: refresh, sessionId: session);
  }

  @override
  Future<void> saveTokens(StoredTokens tokens) async {
    await _storage.write(key: _kAccess, value: tokens.accessToken);
    await _storage.write(key: _kRefresh, value: tokens.refreshToken);
    if (tokens.sessionId != null) {
      await _storage.write(key: _kSession, value: tokens.sessionId);
    }
  }

  @override
  Future<void> clearTokens() async {
    await _storage.delete(key: _kAccess);
    await _storage.delete(key: _kRefresh);
    await _storage.delete(key: _kSession);
  }

  @override
  Future<bool> isBiometricEnabled() async => (await _storage.read(key: _kBiometric)) == 'true';

  @override
  Future<void> setBiometricEnabled(bool enabled) async =>
      _storage.write(key: _kBiometric, value: enabled ? 'true' : 'false');

  @override
  Future<bool> isOnboardingComplete() async => (await _storage.read(key: _kOnboarded)) == 'true';

  @override
  Future<void> setOnboardingComplete() async => _storage.write(key: _kOnboarded, value: 'true');
}

class InMemoryTokenStore implements SecureTokenStore {
  StoredTokens? _tokens;
  bool _biometric = false;
  bool _onboarded = false;

  @override
  Future<StoredTokens?> readTokens() async => _tokens;

  @override
  Future<void> saveTokens(StoredTokens tokens) async => _tokens = tokens;

  @override
  Future<void> clearTokens() async => _tokens = null;

  @override
  Future<bool> isBiometricEnabled() async => _biometric;

  @override
  Future<void> setBiometricEnabled(bool enabled) async => _biometric = enabled;

  @override
  Future<bool> isOnboardingComplete() async => _onboarded;

  @override
  Future<void> setOnboardingComplete() async => _onboarded = true;
}
