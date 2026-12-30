import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/network/api_client.dart';
import '../../../core/providers.dart';
import '../data/auth_repository_impl.dart';
import '../domain/auth_models.dart';

final authRepositoryProvider = Provider<AuthRepository>((ref) {
  return AuthRepositoryImpl(
    api: ref.watch(apiClientProvider),
    tokenStore: ref.watch(tokenStoreProvider),
  );
});

class AuthState {
  const AuthState({
    this.user,
    this.isAuthenticated = false,
    this.isLoading = false,
    this.mfaPendingEmail,
    this.mfaPendingPassword,
    this.error,
  });

  final AuthUser? user;
  final bool isAuthenticated;
  final bool isLoading;
  final String? mfaPendingEmail;
  final String? mfaPendingPassword;
  final String? error;

  AuthState copyWith({
    AuthUser? user,
    bool? isAuthenticated,
    bool? isLoading,
    String? mfaPendingEmail,
    String? mfaPendingPassword,
    String? error,
    bool clearError = false,
  }) =>
      AuthState(
        user: user ?? this.user,
        isAuthenticated: isAuthenticated ?? this.isAuthenticated,
        isLoading: isLoading ?? this.isLoading,
        mfaPendingEmail: mfaPendingEmail ?? this.mfaPendingEmail,
        mfaPendingPassword: mfaPendingPassword ?? this.mfaPendingPassword,
        error: clearError ? null : (error ?? this.error),
      );
}

class AuthController extends StateNotifier<AuthState> {
  AuthController(this._ref) : super(const AuthState());

  final Ref _ref;

  Future<bool> bootstrapSession() async {
    final store = _ref.read(tokenStoreProvider);
    final tokens = await store.readTokens();
    if (tokens == null) {
      state = const AuthState(isAuthenticated: false);
      return false;
    }
    try {
      final user = await _ref.read(authRepositoryProvider).me();
      state = AuthState(user: user, isAuthenticated: true);
      return true;
    } catch (_) {
      await store.clearTokens();
      state = const AuthState(isAuthenticated: false);
      return false;
    }
  }

  Future<bool> register(String email, String password) async {
    state = state.copyWith(isLoading: true, clearError: true);
    try {
      await _ref.read(authRepositoryProvider).register(email: email, password: password);
      state = state.copyWith(isLoading: false);
      return true;
    } on ApiException catch (e) {
      state = state.copyWith(isLoading: false, error: e.message);
      return false;
    } catch (_) {
      state = state.copyWith(isLoading: false, error: 'Registration failed.');
      return false;
    }
  }

  /// Returns 'ok', 'mfa_required', or 'error'.
  Future<String> login(String email, String password, {String? mfaCode}) async {
    state = state.copyWith(isLoading: true, clearError: true);
    try {
      await _ref.read(authRepositoryProvider).login(email: email, password: password, mfaCode: mfaCode);
      final user = await _ref.read(authRepositoryProvider).me();
      state = AuthState(user: user, isAuthenticated: true);
      return 'ok';
    } on ApiException catch (e) {
      if (e.code == 'MFA_REQUIRED') {
        state = state.copyWith(
          isLoading: false,
          mfaPendingEmail: email,
          mfaPendingPassword: password,
        );
        return 'mfa_required';
      }
      state = state.copyWith(isLoading: false, error: e.message);
      return 'error';
    } catch (_) {
      state = state.copyWith(isLoading: false, error: 'Unable to sign in.');
      return 'error';
    }
  }

  Future<void> logout() async {
    await _ref.read(authRepositoryProvider).logout();
    state = const AuthState(isAuthenticated: false);
  }
}

final authControllerProvider = StateNotifierProvider<AuthController, AuthState>(
  (ref) => AuthController(ref),
);
