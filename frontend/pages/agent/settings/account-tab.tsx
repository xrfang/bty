import { useRef, useState } from 'react';
import { ThreeDotsIcon } from '@/components/icons';
import { PasswordInput } from '@/components/PasswordInput';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import { useClickOutside } from '@/hooks/use-click-outside';
import { useEscape } from '@/hooks/use-escape';
import { createUser, deleteUser, type User, updateUser } from '@/lib/api';
import { copyToClipboard } from '@/lib/clipboard';
import { FormLabel } from '@/pages/agent/settings/form-label';

function formatCreated(sec: number): string {
  if (!sec) return '';
  const d = new Date(sec * 1000);
  // 转换为本地时区（浏览器所在时区，通常与服务器时区一致），精确到分钟
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  const h = String(d.getHours()).padStart(2, '0');
  const min = String(d.getMinutes()).padStart(2, '0');
  return `${y}-${m}-${day} ${h}:${min}`;
}

interface UserCardProps {
  user: User;
  isCurrentUser: boolean;
  isAdmin: boolean;
  onEdit: (user: User) => void;
  onChangePassword: (user: User) => void;
  onDelete: (user: User) => void;
}

function UserCard({
  user,
  isCurrentUser,
  isAdmin,
  onEdit,
  onChangePassword,
  onDelete,
}: UserCardProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);

  useClickOutside(menuRef, () => setMenuOpen(false), menuOpen);

  const canEdit = isCurrentUser || isAdmin;
  const canChangePassword = isCurrentUser || isAdmin;
  const canDelete = isAdmin && !isCurrentUser;
  const showActions = canEdit || canChangePassword || canDelete;

  return (
    <div className="relative bg-white dark:bg-neutral-900 rounded-lg shadow border border-neutral-200 dark:border-neutral-800 p-4 w-full sm:w-80 flex flex-col">
      {showActions && (
        <div className="absolute top-2 right-2" ref={menuRef} onClick={(e) => e.stopPropagation()}>
          <button
            type="button"
            onClick={() => setMenuOpen(!menuOpen)}
            className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded hover:bg-neutral-100 dark:hover:bg-neutral-800 text-neutral-500`}
            aria-label="操作菜单"
          >
            <ThreeDotsIcon />
          </button>
          {menuOpen && (
            <div className="absolute right-0 top-full mt-1 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-10 w-32">
              {canEdit && (
                <button
                  type="button"
                  onClick={() => {
                    setMenuOpen(false);
                    onEdit(user);
                  }}
                  className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
                >
                  编辑
                </button>
              )}
              {canChangePassword && (
                <button
                  type="button"
                  onClick={() => {
                    setMenuOpen(false);
                    onChangePassword(user);
                  }}
                  className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
                >
                  {isCurrentUser ? '修改密码' : '重置密码'}
                </button>
              )}
              {canDelete && (
                <button
                  type="button"
                  onClick={() => {
                    setMenuOpen(false);
                    onDelete(user);
                  }}
                  className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-red-600 dark:text-red-400"
                >
                  删除
                </button>
              )}
            </div>
          )}
        </div>
      )}
      <div className="flex items-start gap-3">
        <div className="w-12 h-12 rounded-full bg-primary-100 dark:bg-primary-900 flex items-center justify-center text-primary-600 dark:text-primary-400 text-xl font-bold flex-shrink-0">
          {user.name?.[0] || user.login[0]}
        </div>
        <div className="flex-1 min-w-0 pr-6">
          <div className="flex items-center gap-2 flex-wrap">
            <span className="font-medium truncate">{user.name || user.login}</span>
            {user.admin === '1' && (
              <span className="px-1.5 py-0.5 text-xs bg-primary-100 dark:bg-primary-900 text-primary-700 dark:text-primary-300 rounded">
                管理员
              </span>
            )}
            {isCurrentUser && (
              <span className="px-1.5 py-0.5 text-xs bg-blue-100 dark:bg-blue-900 text-blue-700 dark:text-blue-300 rounded">
                当前用户
              </span>
            )}
          </div>
          <div className="text-sm text-neutral-500 truncate">{user.login}</div>
          <div className="text-xs text-neutral-400 mt-1">创建于 {formatCreated(user.created)}</div>
        </div>
      </div>
    </div>
  );
}

interface CreateUserModalProps {
  onCreate: (data: {
    login: string;
    name?: string;
    passwd: string;
    admin?: boolean;
  }) => Promise<void>;
  onClose: () => void;
}

function CreateUserModal({ onCreate, onClose }: CreateUserModalProps) {
  useEscape(onClose);
  const [login, setLogin] = useState('');
  const [name, setName] = useState('');
  const [passwd, setPasswd] = useState('');
  const [isAdmin, setIsAdmin] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  // 必填字段：trim 后空 → submit 按钮 disabled（仅 UI 反馈，不做错误检查；所有业务校验由后端执行）
  const loginEmpty = !login.trim();
  const passwdEmpty = !passwd.trim();
  const canSubmit = !loginEmpty && !passwdEmpty;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true);
    setError('');
    try {
      await onCreate({
        login: login.trim(),
        name: name.trim() || undefined,
        passwd: passwd,
        admin: isAdmin,
      });
      onClose();
    } catch (err: any) {
      setError(err.mesg || '创建失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-4">创建用户</h3>
        <form onSubmit={handleSubmit} className="space-y-4" autoComplete="off">
          <div>
            <FormLabel required>登录名</FormLabel>
            <Input value={login} onChange={(e) => setLogin(e.target.value)} placeholder="登录名" />
          </div>
          <div>
            <FormLabel>显示名称</FormLabel>
            <Input
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="显示名称（可选）"
            />
          </div>
          <div>
            <FormLabel required>密码</FormLabel>
            <PasswordInput value={passwd} onChange={setPasswd} placeholder="密码" />
          </div>
          {error && <p className="text-sm text-red-500">{error}</p>}
          <div className="flex items-center justify-between gap-2 pt-2">
            <label className="flex items-center gap-2 text-sm cursor-pointer select-none">
              <input
                type="checkbox"
                checked={isAdmin}
                onChange={(e) => setIsAdmin(e.target.checked)}
                className="h-4 w-4 rounded border-neutral-300 text-primary-600 focus:ring-primary-500 dark:border-neutral-700 dark:bg-neutral-900"
              />
              <span>该用户为管理员</span>
            </label>
            <div className="flex gap-2">
              <Button type="button" variant="outline" onClick={onClose} disabled={loading}>
                取消
              </Button>
              <Button type="submit" disabled={loading || !canSubmit}>
                {loading ? '创建中...' : '创建'}
              </Button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}

interface ResetPasswordModalProps {
  password: string;
  onClose: () => void;
}

function ResetPasswordModal({ password, onClose }: ResetPasswordModalProps) {
  useEscape(onClose);

  // 复制失败时提示用户手动复制（密码已经在 readonly 输入框里，方便选中）
  // null = 未尝试；true = 已成功；false = 失败（提示手动复制）
  const [copyState, setCopyState] = useState<boolean | null>(null);
  const handleClose = async () => {
    const ok = await copyToClipboard(password);
    if (ok) {
      onClose();
      return;
    }
    // 复制失败：停留在模态框，提示手动复制，并自动选中输入框方便用户 Ctrl+C
    setCopyState(false);
    requestAnimationFrame(() => {
      const input = document.getElementById('reset-password-input') as HTMLInputElement | null;
      input?.focus();
      input?.select();
    });
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-2">重置密码成功</h3>
        <p className="text-sm text-neutral-600 dark:text-neutral-400 mb-4">
          已为用户生成随机密码，请妥善保存：
        </p>
        <Input
          id="reset-password-input"
          value={password}
          readOnly
          onFocus={(e) => e.currentTarget.select()}
          className="font-mono"
        />
        {copyState === false && (
          <p className="text-sm text-red-500 mt-2">
            自动复制失败，请手动选中后按 Ctrl/Cmd + C 复制。
          </p>
        )}
        <div className="flex justify-center mt-6">
          <Button onClick={handleClose} className="w-full">
            关闭并复制密码到剪贴板
          </Button>
        </div>
      </div>
    </div>
  );
}

interface EditUserModalProps {
  user: User;
  isCurrentUser?: boolean;
  onSave: (id: string, data: { name?: string; admin?: boolean }) => Promise<void>;
  onClose: () => void;
}

function EditUserModal({ user, isCurrentUser, onSave, onClose }: EditUserModalProps) {
  useEscape(onClose);
  const [name, setName] = useState(user.name);
  const [isAdmin, setIsAdmin] = useState(user.admin === '1');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  // name 是后端校验的必填项；trim 后空时按钮 disabled（仅 UI 反馈，不做错误检查）
  const nameEmpty = !name.trim();
  const canSubmit = !nameEmpty;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    const data: { name?: string; admin?: boolean } = {};
    if (name !== user.name) {
      data.name = name;
    }
    const origAdmin = user.admin === '1';
    if (isAdmin !== origAdmin) {
      data.admin = isAdmin;
    }
    if (data.name === undefined && data.admin === undefined) {
      onClose();
      return;
    }

    setLoading(true);
    try {
      await onSave(user.id, data);
      onClose();
    } catch (err: any) {
      setError(err.mesg || '保存失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-4">编辑用户</h3>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <FormLabel>登录名</FormLabel>
            <Input value={user.login} disabled />
          </div>
          <div>
            <FormLabel>显示名称</FormLabel>
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="显示名称" />
          </div>
          {error && <p className="text-sm text-red-500">{error}</p>}
          <div className="flex items-center justify-end gap-2 pt-2">
            {!isCurrentUser && (
              <label className="flex items-center gap-2 text-sm cursor-pointer select-none mr-auto">
                <input
                  type="checkbox"
                  checked={isAdmin}
                  onChange={(e) => setIsAdmin(e.target.checked)}
                  className="h-4 w-4 rounded border-neutral-300 text-primary-600 focus:ring-primary-500 dark:border-neutral-700 dark:bg-neutral-900"
                />
                <span>该用户为管理员</span>
              </label>
            )}
            <div className="flex gap-2">
              <Button type="button" variant="outline" onClick={onClose} disabled={loading}>
                取消
              </Button>
              <Button type="submit" disabled={loading || !canSubmit}>
                {loading ? '保存中...' : '保存'}
              </Button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}

interface ChangePasswordModalProps {
  user: User;
  isCurrentUser: boolean;
  onSave: (
    id: string,
    data: { name?: string; passwd?: string; oldpass?: string },
  ) => Promise<{ password?: string }>;
  onClose: () => void;
}

function ChangePasswordModal({ user, isCurrentUser, onSave, onClose }: ChangePasswordModalProps) {
  useEscape(onClose);
  const [oldPass, setOldPass] = useState('');
  const [newPass, setNewPass] = useState('');
  const [confirmPass, setConfirmPass] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  // 全部 trim 后空 → disabled（仅 UI 反馈，不做错误检查，包括"两次密码不一致"由后端校验）
  const oldEmpty = !oldPass.trim();
  const newEmpty = !newPass.trim();
  const confirmEmpty = !confirmPass.trim();
  const canSubmit = !oldEmpty && !newEmpty && !confirmEmpty;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    // 业务规则：两次新密码必须一致（前端校验——后端只接收单字段 newPass，没有必要让它做重复比较）
    if (newPass !== confirmPass) {
      setError('两次输入的新密码不一致');
      return;
    }
    setLoading(true);
    try {
      await onSave(user.id, { passwd: newPass, oldpass: oldPass });
      onClose();
    } catch (err: any) {
      setError(err.mesg || '修改密码失败');
    } finally {
      setLoading(false);
    }
  };

  const handleReset = async () => {
    setLoading(true);
    setError('');
    try {
      await onSave(user.id, { passwd: 'reset' });
      onClose();
    } catch (err: any) {
      setError(err.mesg || '重置密码失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-4">{isCurrentUser ? '修改密码' : '重置密码'}</h3>
        {isCurrentUser ? (
          <form onSubmit={handleSubmit} className="space-y-4">
            <div>
              <FormLabel required>当前密码</FormLabel>
              <PasswordInput
                value={oldPass}
                onChange={setOldPass}
                placeholder="当前密码"
                autoComplete="current-password"
              />
            </div>
            <div>
              <FormLabel required>新密码</FormLabel>
              <PasswordInput value={newPass} onChange={setNewPass} placeholder="新密码" />
            </div>
            <div>
              <FormLabel required>确认新密码</FormLabel>
              <PasswordInput
                value={confirmPass}
                onChange={setConfirmPass}
                placeholder="再次输入新密码"
              />
            </div>
            {error && <p className="text-sm text-red-500">{error}</p>}
            <div className="flex justify-end gap-2 pt-2">
              <Button type="button" variant="outline" onClick={onClose} disabled={loading}>
                取消
              </Button>
              <Button type="submit" disabled={loading || !canSubmit}>
                {loading ? '保存中...' : '保存'}
              </Button>
            </div>
          </form>
        ) : (
          <div className="space-y-4">
            <p className="text-sm text-neutral-600 dark:text-neutral-400">
              将为用户 <strong>{user.name || user.login}</strong> 生成一个随机密码。
            </p>
            {error && <p className="text-sm text-red-500">{error}</p>}
            <div className="flex justify-end gap-2 pt-2">
              <Button type="button" variant="outline" onClick={onClose} disabled={loading}>
                取消
              </Button>
              <Button onClick={handleReset} disabled={loading}>
                {loading ? '重置中...' : '生成随机密码'}
              </Button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

interface DeleteConfirmModalProps {
  user: User;
  onConfirm: (id: string) => Promise<void>;
  onClose: () => void;
}

function DeleteConfirmModal({ user, onConfirm, onClose }: DeleteConfirmModalProps) {
  useEscape(onClose);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const handleDelete = async () => {
    setLoading(true);
    setError('');
    try {
      await onConfirm(user.id);
      onClose();
    } catch (err: any) {
      setError(err.mesg || '删除失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-2">确认删除</h3>
        <p className="text-neutral-600 dark:text-neutral-400">
          确定要删除用户 <strong>{user.name || user.login}</strong> 吗？此操作不可撤销。
        </p>
        {error && <p className="text-sm text-red-500 mt-2">{error}</p>}
        <div className="flex justify-end gap-2 mt-4">
          <Button variant="outline" onClick={onClose} disabled={loading}>
            取消
          </Button>
          <Button variant="destructive" onClick={handleDelete} disabled={loading}>
            {loading ? '删除中...' : '删除'}
          </Button>
        </div>
      </div>
    </div>
  );
}

interface AccountTabProps {
  currentUser: User | null;
  users: User[];
  loading: boolean;
  error: string;
  isAdmin: boolean;
  onRefresh: () => void;
}

export function AccountTab({
  currentUser,
  users,
  loading,
  error,
  isAdmin,
  onRefresh,
}: AccountTabProps) {
  const [showCreateModal, setShowCreateModal] = useState(false);
  const [editingUser, setEditingUser] = useState<User | null>(null);
  const [changingPasswordUser, setChangingPasswordUser] = useState<User | null>(null);
  const [deletingUser, setDeletingUser] = useState<User | null>(null);
  const [resetPassword, setResetPassword] = useState('');

  const handleCreate = async (data: {
    login: string;
    name?: string;
    passwd: string;
    admin?: boolean;
  }) => {
    const payload: { login: string; name?: string; passwd: string; admin?: string } = {
      login: data.login,
      name: data.name,
      passwd: data.passwd,
    };
    if (data.admin !== undefined) payload.admin = data.admin ? '1' : '0';
    await createUser(payload);
    await onRefresh();
  };
  const handleEdit = (user: User) => setEditingUser(user);
  const handleSaveEdit = async (id: string, data: { name?: string; admin?: boolean }) => {
    const payload: { name?: string; admin?: string } = { name: data.name };
    if (data.admin !== undefined) payload.admin = data.admin ? '1' : '0';
    await updateUser(id, payload);
    await onRefresh();
  };
  const handleChangePassword = (user: User) => setChangingPasswordUser(user);
  const handleSavePassword = async (
    id: string,
    data: { name?: string; passwd?: string; oldpass?: string },
  ) => {
    const res = await updateUser(id, data);
    await onRefresh();
    if (res.data?.password) setResetPassword(res.data.password);
    return res.data;
  };
  const handleDelete = (user: User) => setDeletingUser(user);
  const handleConfirmDelete = async (id: string) => {
    await deleteUser(id);
    await onRefresh();
  };

  return (
    <>
      {loading ? (
        <div className="text-center py-8 text-neutral-500">加载中...</div>
      ) : error ? (
        <div className="text-center py-8 text-red-500">{error}</div>
      ) : (
        <>
          <div className="flex flex-wrap gap-4">
            {users.map((user) => (
              <UserCard
                key={user.id}
                user={user}
                isCurrentUser={user.id === currentUser?.id}
                isAdmin={isAdmin}
                onEdit={handleEdit}
                onChangePassword={handleChangePassword}
                onDelete={handleDelete}
              />
            ))}
          </div>
          {isAdmin && (
            <div className="mt-4 flex justify-center sm:justify-start">
              <Button size="sm" onClick={() => setShowCreateModal(true)}>
                创建用户
              </Button>
            </div>
          )}
        </>
      )}

      {showCreateModal && (
        <CreateUserModal onCreate={handleCreate} onClose={() => setShowCreateModal(false)} />
      )}
      {editingUser && (
        <EditUserModal
          user={editingUser}
          isCurrentUser={editingUser.id === currentUser?.id}
          onSave={handleSaveEdit}
          onClose={() => setEditingUser(null)}
        />
      )}
      {changingPasswordUser && (
        <ChangePasswordModal
          user={changingPasswordUser}
          isCurrentUser={changingPasswordUser.id === currentUser?.id}
          onSave={handleSavePassword}
          onClose={() => setChangingPasswordUser(null)}
        />
      )}
      {deletingUser && (
        <DeleteConfirmModal
          user={deletingUser}
          onConfirm={handleConfirmDelete}
          onClose={() => setDeletingUser(null)}
        />
      )}
      {resetPassword && (
        <ResetPasswordModal password={resetPassword} onClose={() => setResetPassword('')} />
      )}
    </>
  );
}
