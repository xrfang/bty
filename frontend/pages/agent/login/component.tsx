import { useEffect, useState } from 'react';
import { Logo } from '@/components/icons';
import { PasswordInput } from '@/components/PasswordInput';
import { ThemeToggle } from '@/components/ThemeToggle';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { get, post } from '@/lib/api';

export default function LoginPage() {
  const [login, setLogin] = useState('');
  const [passwd, setPasswd] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [noUser, setNoUser] = useState(false);

  useEffect(() => {
    get('/api/init')
      .then(({ data }) => {
        if (data === 0) {
          setNoUser(true);
        }
      })
      .catch(() => {});
  }, []);

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true);
    setError('');

    try {
      await post('/api/login', { login, passwd });
      window.location.href = '/chat';
    } catch (err: any) {
      setError(err.mesg || '登录失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="min-h-screen flex items-center justify-center bg-neutral-50 dark:bg-neutral-950 px-4">
      <div className="w-full max-w-sm">
        <div className="text-center mb-8">
          <div className="relative inline-block">
            <h1>
              <Logo size={36} />
            </h1>
            <div className="absolute -top-1 -right-8">
              <ThemeToggle />
            </div>
          </div>
          <p className="text-neutral-500 dark:text-neutral-400 mt-2">From seeds to solutions</p>
        </div>

        <form onSubmit={handleLogin} className="space-y-4">
          <Input
            type="text"
            placeholder="登录名"
            value={login}
            onChange={(e) => setLogin(e.target.value)}
            disabled={noUser}
            className="w-full text-base"
          />
          <PasswordInput
            placeholder="密码"
            value={passwd}
            onChange={setPasswd}
            disabled={noUser}
            className="w-full text-base"
          />

          {noUser && (
            <p className="text-sm text-neutral-500 dark:text-neutral-400 text-center">
              尚未创建账号，请先在服务器上运行：bty init 管理员名
            </p>
          )}
          {error && <p className="text-sm text-red-500 dark:text-red-400 text-center">{error}</p>}

          <Button type="submit" className="w-full text-base">
            {loading ? '登录中...' : '登录'}
          </Button>
        </form>
      </div>
    </div>
  );
}
