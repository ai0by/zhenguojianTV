import 'package:duanju_app/update_downloader.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  group('UpdateChunkPlan', () {
    test('small files use a single chunk', () {
      final plan = UpdateChunkPlan.plan(512 << 10);
      expect(plan, hasLength(1));
      expect(plan.single.start, 0);
      expect(plan.single.end, (512 << 10) - 1);
    });

    test('chunks are contiguous, complete and within 1-2 MB', () {
      for (final size in [3 << 20, 30 << 20, 96 << 20, (96 << 20) + 12345]) {
        final plan = UpdateChunkPlan.plan(size);
        expect(plan.first.start, 0);
        expect(plan.last.end, size - 1);
        var covered = 0;
        for (var i = 0; i < plan.length; i++) {
          expect(plan[i].index, i);
          expect(plan[i].span, greaterThan(0));
          expect(plan[i].span, lessThanOrEqualTo(2 << 20));
          if (i > 0) expect(plan[i].start, plan[i - 1].end + 1);
          covered += plan[i].span;
        }
        expect(covered, size);
      }
    });

    test('a 96 MB package yields many more chunks than workers', () {
      final plan = UpdateChunkPlan.plan(96 << 20);
      expect(plan.length, greaterThan(UpdateDownloader.workerCount * 4));
      expect(UpdateChunkPlan.chunkSizeFor(96 << 20), 2 << 20);
      expect(UpdateChunkPlan.chunkSizeFor(30 << 20), 1 << 20);
    });

    test('empty size yields no chunks', () {
      expect(UpdateChunkPlan.plan(0), isEmpty);
    });
  });

  group('UpdateMirrorScheduler', () {
    UpdateMirrorScheduler scheduler() => UpdateMirrorScheduler([
      UpdateMirrorState(url: 'https://a', bytesPerSecond: 4 << 20),
      UpdateMirrorState(url: 'https://b', bytesPerSecond: 2 << 20),
      UpdateMirrorState(url: 'https://c', bytesPerSecond: 1 << 20),
      UpdateMirrorState(url: 'https://d', bytesPerSecond: 512 << 10),
      UpdateMirrorState(url: 'https://e', bytesPerSecond: 256 << 10),
    ]);

    test('first four concurrent picks land on distinct mirrors', () {
      final mirrors = scheduler();
      final picked = [
        for (var i = 0; i < UpdateDownloader.workerCount; i++)
          mirrors.pick(requireRange: true)!.url,
      ];
      expect(picked.toSet(), hasLength(UpdateDownloader.workerCount));
      expect(picked.first, 'https://a');
    });

    test('a freed worker reuses the fastest mirror first', () {
      final mirrors = scheduler();
      final held = [
        for (var i = 0; i < UpdateDownloader.workerCount; i++)
          mirrors.pick(requireRange: true)!,
      ];
      mirrors.release(held.first);
      expect(mirrors.pick(requireRange: true)!.url, 'https://a');
    });

    test('retry excludes the previous mirror when alternatives exist', () {
      final mirrors = scheduler();
      expect(
        mirrors.pick(requireRange: true, excludeUrl: 'https://a')!.url,
        isNot('https://a'),
      );
    });

    test('range picks skip mirrors without Range support', () {
      final mirrors = UpdateMirrorScheduler([
        UpdateMirrorState(
          url: 'https://a',
          bytesPerSecond: 8 << 20,
          rangeSupported: false,
        ),
        UpdateMirrorState(url: 'https://b', bytesPerSecond: 1 << 20),
      ]);
      expect(mirrors.pick(requireRange: true)!.url, 'https://b');
      expect(mirrors.hasRangeMirror, isTrue);
      mirrors.mirrors.last.rangeSupported = false;
      expect(mirrors.hasRangeMirror, isFalse);
      expect(mirrors.pick(requireRange: true), isNull);
    });

    test('cooling-down mirrors are skipped, then become eligible again', () {
      // 只用快/慢两条镜像：失败过的镜像会被降速并带 1.5x 惩罚权重，若慢镜像
      // 速度接近（如 2MB vs 2.2MB），冷却结束后仍会按负载分数排在前面 ——
      // 这里要验证的是「冷却结束后重新可选」，用差距足够大的慢镜像。
      final mirrors = UpdateMirrorScheduler([
        UpdateMirrorState(url: 'https://a', bytesPerSecond: 4 << 20),
        UpdateMirrorState(url: 'https://b', bytesPerSecond: 256 << 10),
      ]);
      final fastest = mirrors.mirrors.first;
      mirrors.recordFailure(fastest);
      final held = mirrors.pick(requireRange: true)!;
      expect(held.url, 'https://b');
      final later = DateTime.now().add(const Duration(seconds: 30));
      mirrors.release(held);
      expect(mirrors.pick(requireRange: true, now: later)!.url, 'https://a');
    });

    test('success samples move the mirror weight toward observed speed', () {
      final mirrors = scheduler();
      final slow = mirrors.mirrors.last;
      final before = slow.bytesPerSecond;
      mirrors.recordSuccess(slow, 2 << 20);
      expect(slow.bytesPerSecond, greaterThan(before));
      expect(slow.bytesPerSecond, lessThan(2 << 20));
      mirrors.recordSlow(slow, 64 << 10);
      expect(slow.bytesPerSecond, lessThan(2 << 20));
      expect(slow.cooldownUntil, isNotNull);
    });

    test('median and best exclude the current mirror', () {
      final mirrors = scheduler();
      expect(
        mirrors.bestBps(excludeUrl: 'https://a', requireRange: true),
        2 << 20,
      );
      expect(
        mirrors.medianBps(excludeUrl: 'https://a', requireRange: true),
        (512 << 10) + (256 << 10),
      );
    });
  });

  group('attemptTooSlow', () {
    test('relative slowness against the median triggers a switch', () {
      expect(
        UpdateDownloader.attemptTooSlow(
          bytesPerSecond: 100 << 10,
          medianOtherBytesPerSecond: 1 << 20,
          bestOtherBytesPerSecond: 2 << 20,
          remainingBytes: 2 << 20,
        ),
        isTrue,
      );
    });

    test('near-median speed keeps going', () {
      expect(
        UpdateDownloader.attemptTooSlow(
          bytesPerSecond: 400 << 10,
          medianOtherBytesPerSecond: 1 << 20,
          bestOtherBytesPerSecond: 2 << 20,
          remainingBytes: 2 << 20,
        ),
        isFalse,
      );
    });

    test('no better alternative means no switch', () {
      expect(
        UpdateDownloader.attemptTooSlow(
          bytesPerSecond: 8 << 10,
          medianOtherBytesPerSecond: 0,
          bestOtherBytesPerSecond: 0,
          remainingBytes: 2 << 20,
        ),
        isFalse,
      );
    });

    test('a nearly finished chunk is left to complete', () {
      expect(
        UpdateDownloader.attemptTooSlow(
          bytesPerSecond: 8 << 10,
          medianOtherBytesPerSecond: 1 << 20,
          bestOtherBytesPerSecond: 2 << 20,
          remainingBytes: 128 << 10,
        ),
        isFalse,
      );
    });

    test('absolute floor needs a materially better alternative', () {
      expect(
        UpdateDownloader.attemptTooSlow(
          bytesPerSecond: 16 << 10,
          medianOtherBytesPerSecond: 24 << 10,
          bestOtherBytesPerSecond: 32 << 10,
          remainingBytes: 2 << 20,
        ),
        isFalse,
      );
      expect(
        UpdateDownloader.attemptTooSlow(
          bytesPerSecond: 16 << 10,
          medianOtherBytesPerSecond: 64 << 10,
          bestOtherBytesPerSecond: 128 << 10,
          remainingBytes: 2 << 20,
        ),
        isTrue,
      );
    });
  });

  group('progressFor', () {
    test('download progress reserves the last stretch for verifying', () {
      expect(
        UpdateDownloader.progressFor(
          stage: UpdateDownloadStage.downloading,
          received: 100,
          total: 100,
          verifyFraction: 0,
        ),
        closeTo(0.95, 0.0001),
      );
      expect(
        UpdateDownloader.progressFor(
          stage: UpdateDownloadStage.downloading,
          received: 50,
          total: 100,
          verifyFraction: 0,
        ),
        closeTo(0.475, 0.0001),
      );
    });

    test('verifying progress advances from the reserved stretch to 1', () {
      double at(double fraction) => UpdateDownloader.progressFor(
        stage: UpdateDownloadStage.verifying,
        received: 100,
        total: 100,
        verifyFraction: fraction,
      );
      expect(at(0), closeTo(0.95, 0.0001));
      expect(at(0.5), closeTo(0.975, 0.0001));
      expect(at(1), closeTo(1, 0.0001));
      expect(at(0.25), lessThan(at(0.75)));
    });

    test('ready is complete and unknown totals stay indeterminate', () {
      expect(
        UpdateDownloader.progressFor(
          stage: UpdateDownloadStage.ready,
          received: 0,
          total: 0,
          verifyFraction: 0,
        ),
        1,
      );
      expect(
        UpdateDownloader.progressFor(
          stage: UpdateDownloadStage.downloading,
          received: 10,
          total: 0,
          verifyFraction: 0,
        ),
        0,
      );
    });
  });

  group('probe and header parsing', () {
    test('probe speed uses sustained throughput after the first chunk', () {
      final bps = UpdateDownloader.probeBytesPerSecond(
        bytes: 512 << 10,
        firstChunkBytes: 64 << 10,
        totalMs: 1400,
        firstByteMs: 400,
      );
      expect(bps, (448 << 10) * 1000 ~/ 1000);
    });

    test('short probes fall back to whole-request speed', () {
      final bps = UpdateDownloader.probeBytesPerSecond(
        bytes: 64 << 10,
        firstChunkBytes: 64 << 10,
        totalMs: 500,
        firstByteMs: 450,
      );
      expect(bps, (64 << 10) * 1000 ~/ 500);
      expect(
        UpdateDownloader.probeBytesPerSecond(
          bytes: 0,
          firstChunkBytes: 0,
          totalMs: 500,
          firstByteMs: 450,
        ),
        0,
      );
    });

    test('Content-Range parsing handles totals and wildcards', () {
      final parsed = UpdateDownloader.parseContentRange(
        'bytes 1024-2047/4096',
      );
      expect(parsed?.start, 1024);
      expect(parsed?.end, 2047);
      expect(parsed?.total, 4096);
      expect(
        UpdateDownloader.parseContentRange('bytes 0-99/*')?.total,
        0,
      );
      expect(UpdateDownloader.parseContentRange(null), isNull);
      expect(UpdateDownloader.parseContentRange('nonsense'), isNull);
    });
  });

  group('legacyCoveredPrefix', () {
    const range = UpdateChunkRange(index: 2, start: 100, end: 199);

    test('full coverage from adjoining legacy shards', () {
      expect(
        UpdateDownloader.legacyCoveredPrefix(range, [(0, 149), (150, 299)]),
        100,
      );
    });

    test('partial prefix stops at the first gap', () {
      expect(
        UpdateDownloader.legacyCoveredPrefix(range, [(0, 129), (150, 299)]),
        30,
      );
    });

    test('coverage not starting at the chunk start counts as zero', () {
      expect(
        UpdateDownloader.legacyCoveredPrefix(range, [(120, 299)]),
        0,
      );
      expect(UpdateDownloader.legacyCoveredPrefix(range, const []), 0);
    });
  });
}
