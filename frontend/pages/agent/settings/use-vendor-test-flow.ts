import { type MutableRefObject, useEffect, useRef, useState } from 'react';

type TestPhase = 'idle' | 'testing' | 'testFailed';

interface FailedBaseline {
  baseUrl: string;
  apiKey: string;
}

interface UseVendorTestFlowReturn {
  phase: TestPhase;
  setPhase: (p: TestPhase) => void;
  testError: string;
  setTestError: (s: string) => void;
  testErrDetail: string;
  setTestErrDetail: (s: string) => void;
  failedBaselineRef: MutableRefObject<FailedBaseline | null>;
  /** 仅当正在测试；modal 需结合自己的 loading 算 isBusy */
  isTesting: boolean;
}

/**
 * Vendor/Model 保存时测试连接的状态机：
 * - phase: idle | testing | testFailed
 * - failedBaselineRef: 进入 testFailed 时记下的 baseUrl/apiKey 快照
 * - 用户改字段（相对快照）→ 自动清错误回 idle
 */
export function useVendorTestFlow(baseUrl: string, apiKey: string): UseVendorTestFlowReturn {
  const [phase, setPhase] = useState<TestPhase>('idle');
  const [testError, setTestError] = useState('');
  const [testErrDetail, setTestErrDetail] = useState('');
  const failedBaselineRef = useRef<FailedBaseline | null>(null);

  // 进入 testFailed 时记下"失败的字段快照"
  useEffect(() => {
    if (phase === 'testFailed' && failedBaselineRef.current === null) {
      failedBaselineRef.current = { baseUrl, apiKey };
    }
  }, [phase, baseUrl, apiKey]);

  // 改字段（相对快照）→ 自动清错误回 idle
  useEffect(() => {
    if (phase !== 'testFailed') return;
    const baseline = failedBaselineRef.current;
    if (!baseline) return;
    if (baseUrl !== baseline.baseUrl || apiKey !== baseline.apiKey) {
      setTestError('');
      setTestErrDetail('');
      setPhase('idle');
      failedBaselineRef.current = null;
    }
  }, [baseUrl, apiKey, phase]);

  return {
    phase,
    setPhase,
    testError,
    setTestError,
    testErrDetail,
    setTestErrDetail,
    failedBaselineRef,
    isTesting: phase === 'testing',
  };
}
