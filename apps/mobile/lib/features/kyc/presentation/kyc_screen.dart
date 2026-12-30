import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/network/api_client.dart';
import '../../../core/providers.dart';
import '../../../core/theme/app_theme.dart';
import '../../../core/widgets/common_widgets.dart';

/// Screen 6: KYC onboarding and identity verification screen.
class KycScreen extends ConsumerStatefulWidget {
  const KycScreen({super.key});

  @override
  ConsumerState<KycScreen> createState() => _KycScreenState();
}

class _KycScreenState extends ConsumerState<KycScreen> {
  final _nameCtrl = TextEditingController();
  final _dobCtrl = TextEditingController(text: '1995-05-15');
  final _nikCtrl = TextEditingController();
  bool _submitting = false;
  String? _statusMessage;
  String? _error;

  @override
  void dispose() {
    _nameCtrl.dispose();
    _dobCtrl.dispose();
    _nikCtrl.dispose();
    super.dispose();
  }

  Future<void> _submitKyc() async {
    setState(() {
      _submitting = true;
      _error = null;
      _statusMessage = null;
    });
    try {
      final api = ref.read(apiClientProvider);
      await api.post('/api/v1/customer/profiles', data: {
        'fullName': _nameCtrl.text.trim(),
        'dateOfBirth': _dobCtrl.text.trim(),
        'identityNumber': _nikCtrl.text.trim(),
      });
      await api.post('/api/v1/customer/kyc/submit');
      setState(() => _statusMessage = 'KYC submitted for compliance review.');
    } on ApiException catch (e) {
      setState(() => _error = e.message);
    } finally {
      if (mounted) setState(() => _submitting = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('Identity Verification (KYC)')),
      body: Column(
        children: [
          const OfflineBanner(),
          Expanded(
            child: ListView(
              padding: const EdgeInsets.all(20),
              children: [
                const Text('Verify your identity', style: TextStyle(fontSize: 20, fontWeight: FontWeight.bold, color: AppColors.navy)),
                const SizedBox(height: 8),
                const Text('Your personal identity data is encrypted at rest and never exposed in logs.', style: TextStyle(color: AppColors.textSecondary)),
                const SizedBox(height: 20),
                TextField(controller: _nameCtrl, decoration: const InputDecoration(labelText: 'Full Legal Name')),
                const SizedBox(height: 14),
                TextField(controller: _dobCtrl, decoration: const InputDecoration(labelText: 'Date of Birth (YYYY-MM-DD)')),
                const SizedBox(height: 14),
                TextField(controller: _nikCtrl, decoration: const InputDecoration(labelText: 'National ID (NIK)')),
                if (_error != null) ...[const SizedBox(height: 12), Text(_error!, style: const TextStyle(color: AppColors.error))],
                if (_statusMessage != null) ...[const SizedBox(height: 12), Text(_statusMessage!, style: const TextStyle(color: AppColors.success, fontWeight: FontWeight.w600))],
                const SizedBox(height: 24),
                ElevatedButton(
                  onPressed: _submitting ? null : _submitKyc,
                  child: _submitting ? const CircularProgressIndicator(color: AppColors.white) : const Text('Submit KYC'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
