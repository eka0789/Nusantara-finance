import '../../../core/network/api_client.dart';
import '../../../core/storage/secure_storage.dart';
import '../domain/auth_models.dart';

class AuthRepositoryImpl implements AuthRepository {
  AuthRepositoryImpl({
    required ApiClient api,
    required SecureTokenStore tokenStore,
  })  : _api = api,
        _tokenStore = tokenStore;

  final ApiClient _api;
  final SecureTokenStore _tokenStore;

  @override
  Future<AuthUser> register({required String email, required String password}) async {
    final data = await _api.post(
      '/api/v1/identity/register',
      data: {'email': email.trim(), 'password': password},
      skipAuth: true,
    ) as Map<String, dynamic>;
    return AuthUser.fromJson(data);
  }

  @override
  Future<StoredTokens> login({
    required String email,
    required String password,
    String? mfaCode,
  }) async {
    final payload = <String, dynamic>{
      'email': email.trim(),
      'password': password,
      if (mfaCode != null && mfaCode.isNotEmpty) 'mfaCode': mfaCode.trim(),
    };
    final data = await _api.post(
      '/api/v1/identity/login',
      data: payload,
      skipAuth: true,
    ) as Map<String, dynamic>;
    final tokens = StoredTokens(
      accessToken: data['accessToken'] as String,
      refreshToken: data['refreshToken'] as String,
      sessionId: data['sessionId'] as String?,
    );
    await _tokenStore.saveTokens(tokens);
    return tokens;
  }

  @override
  Future<AuthUser> me() async {
    final data = await _api.get('/api/v1/identity/me') as Map<String, dynamic>;
    return AuthUser.fromJson(data);
  }

  @override
  Future<void> logout() async {
    try {
      await _api.post('/api/v1/identity/logout');
    } catch (_) {
      // Always clear local credentials even if offline.
    }
    await _tokenStore.clearTokens();
  }
}
