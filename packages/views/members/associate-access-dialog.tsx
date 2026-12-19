"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Check, Copy, KeyRound, Loader2, Plug, Plus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { cn } from "@multica/ui/lib/utils";
import { api } from "@multica/core/api";
import type {
  CreatedAssociateAccessKey,
  MemberWithUser,
} from "@multica/core/types";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { useLocale, useT } from "../i18n";

const accessKey = (wsId: string, memberId: string) =>
  ["workspaces", wsId, "members", memberId, "associate-access"] as const;

function CopyField({ label, value, hint, testId }: { label: string; value: string; hint?: string; testId?: string }) {
  const { t } = useT("settings");
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // Clipboard can be blocked; the value stays selectable in the field.
    }
  };
  return (
    <div className="flex flex-col gap-1">
      <span className="text-caption font-medium text-muted-foreground">{label}</span>
      <div className="flex items-center gap-1.5">
        <Input
          readOnly
          value={value}
          data-testid={testId}
          className="h-8 font-mono text-caption"
          onFocus={(e) => e.currentTarget.select()}
        />
        <IconButton
          variant="ghost"
          size="icon-sm"
          label={copied ? t(($) => $.members.associate.copied) : t(($) => $.members.associate.copy)}
          onClick={() => void copy()}
        >
          {copied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
        </IconButton>
      </div>
      {hint ? <span className="text-caption text-muted-foreground">{hint}</span> : null}
    </div>
  );
}

/** Lists, creates and revokes the ways an associate reaches MCP. */
export function AssociateAccessDialog({
  wsId,
  member,
  open,
  onOpenChange,
}: {
  wsId: string;
  member: MemberWithUser | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("settings");
  const locale = useLocale();
  const qc = useQueryClient();
  const memberId = member?.id ?? "";
  const name = member?.name ?? "";
  const accessQuery = useQuery({
    queryKey: accessKey(wsId, memberId),
    queryFn: () => api.getAssociateAccess(wsId, memberId),
    enabled: open && Boolean(memberId),
  });
  const [keyName, setKeyName] = useState("");
  const [keyAccess, setKeyAccess] = useState<"rw" | "ro">("rw");
  const [creating, setCreating] = useState(false);
  const [created, setCreated] = useState<CreatedAssociateAccessKey | null>(null);
  const [revoking, setRevoking] = useState<string | null>(null);

  const reset = () => {
    setKeyName("");
    setKeyAccess("rw");
    setCreated(null);
  };
  const close = (next: boolean) => {
    if (!next) reset();
    onOpenChange(next);
  };

  const usedText = (lastUsed: string | null) =>
    lastUsed
      ? t(($) => $.members.associate.last_used, { date: new Date(lastUsed).toLocaleDateString(locale) })
      : t(($) => $.members.associate.never_used);

  const createKey = async () => {
    if (!memberId || creating) return;
    setCreating(true);
    try {
      const res = await api.createAssociateAccessKey(wsId, memberId, { name: keyName.trim(), access: keyAccess });
      setCreated(res);
      setKeyName("");
      await qc.invalidateQueries({ queryKey: accessKey(wsId, memberId) });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.members.associate.toast_key_failed));
    } finally {
      setCreating(false);
    }
  };

  const revoke = async (kind: "key" | "connection", id: string) => {
    setRevoking(id);
    try {
      if (kind === "key") await api.revokeAssociateAccessKey(wsId, memberId, id);
      else await api.revokeAssociateConnection(wsId, memberId, id);
      if (created?.id === id) setCreated(null);
      toast.success(t(($) => $.members.associate.toast_revoked));
      await qc.invalidateQueries({ queryKey: accessKey(wsId, memberId) });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.members.associate.toast_revoke_failed));
    } finally {
      setRevoking(null);
    }
  };

  const keys = accessQuery.data?.keys ?? [];
  const connections = accessQuery.data?.connections ?? [];

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t(($) => $.members.associate.access_title, { name })}</DialogTitle>
          <DialogDescription>{t(($) => $.members.associate.access_description, { name })}</DialogDescription>
        </DialogHeader>

        {created ? (
          <div data-testid="associate-created-key" className="flex flex-col gap-3 rounded-lg border border-surface-border bg-muted/60 p-3">
            <p className="text-label font-medium text-foreground">{t(($) => $.members.associate.created_title)}</p>
            <CopyField label={t(($) => $.members.associate.address_label)} value={created.mcp_url} />
            <CopyField
              label={t(($) => $.members.associate.header_label)}
              value={`Bearer ${created.key}`}
              hint={t(($) => $.members.associate.header_hint)}
            />
            <CopyField
              label={t(($) => $.members.associate.link_label)}
              value={created.link_url}
              hint={t(($) => $.members.associate.link_hint, { name })}
              testId="associate-link-url"
            />
          </div>
        ) : null}

        <section className="flex flex-col gap-2">
          <span className="text-caption font-medium text-muted-foreground">{t(($) => $.members.associate.keys_label)}</span>
          {accessQuery.isError ? (
            <p className="text-caption text-destructive">{t(($) => $.members.associate.load_failed)}</p>
          ) : keys.length === 0 && !accessQuery.isLoading ? (
            <p className="text-caption text-muted-foreground">{t(($) => $.members.associate.no_keys)}</p>
          ) : (
            <ul className="flex flex-col divide-y divide-surface-border rounded-lg border border-surface-border">
              {keys.map((k) => (
                <li key={k.id} className="flex items-center gap-2 px-3 py-2">
                  <KeyRound className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-body">{k.name}</div>
                    <div className="truncate text-caption text-muted-foreground">
                      {[
                        `${k.token_prefix}…`,
                        k.scopes.includes("mcp:write") ? t(($) => $.members.associate.access_rw) : t(($) => $.members.associate.access_ro),
                        k.issued_by_name ? t(($) => $.members.associate.added_by, { name: k.issued_by_name }) : null,
                        usedText(k.last_used_at),
                      ].filter(Boolean).join(" · ")}
                    </div>
                  </div>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={revoking === k.id}
                    onClick={() => void revoke("key", k.id)}
                  >
                    {t(($) => $.members.associate.revoke)}
                  </Button>
                </li>
              ))}
            </ul>
          )}
          <div className="flex items-end gap-2">
            <Input
              value={keyName}
              onChange={(e) => setKeyName(e.target.value)}
              placeholder={t(($) => $.members.associate.key_name_placeholder)}
              aria-label={t(($) => $.members.associate.key_name_placeholder)}
              className="h-8 flex-1"
            />
            <div className="flex h-8 overflow-hidden rounded-md border border-surface-border" role="radiogroup">
              {(["rw", "ro"] as const).map((opt) => (
                <button
                  key={opt}
                  type="button"
                  role="radio"
                  aria-checked={keyAccess === opt}
                  onClick={() => setKeyAccess(opt)}
                  className={cn(
                    "px-2 text-caption",
                    keyAccess === opt ? "bg-surface-hover font-medium text-foreground" : "text-muted-foreground",
                  )}
                >
                  {opt === "rw" ? t(($) => $.members.associate.access_rw) : t(($) => $.members.associate.access_ro)}
                </button>
              ))}
            </div>
            <Button size="sm" onClick={() => void createKey()} disabled={creating}>
              {creating ? <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" /> : <Plus />}
              {creating ? t(($) => $.members.associate.creating) : t(($) => $.members.associate.new_key_button)}
            </Button>
          </div>
        </section>

        <section className="flex flex-col gap-2">
          <span className="text-caption font-medium text-muted-foreground">{t(($) => $.members.associate.connections_label)}</span>
          {connections.length === 0 ? (
            <p className="text-caption text-muted-foreground">{t(($) => $.members.associate.no_connections, { name })}</p>
          ) : (
            <ul className="flex flex-col divide-y divide-surface-border rounded-lg border border-surface-border">
              {connections.map((c) => (
                <li key={c.id} className="flex items-center gap-2 px-3 py-2">
                  <Plug className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-body">{c.client_name}</div>
                    <div className="truncate text-caption text-muted-foreground">
                      {[
                        c.approved_by_name ? t(($) => $.members.associate.approved_by, { name: c.approved_by_name }) : null,
                        usedText(c.last_used_at),
                      ].filter(Boolean).join(" · ")}
                    </div>
                  </div>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={revoking === c.id}
                    onClick={() => void revoke("connection", c.id)}
                  >
                    {t(($) => $.members.associate.revoke)}
                  </Button>
                </li>
              ))}
            </ul>
          )}
        </section>

        <DialogFooter>
          <Button variant="outline" onClick={() => close(false)}>
            {t(($) => $.members.associate.done)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Adds an associate: a name is all it needs. */
export function AddAssociateDialog({
  wsId,
  open,
  onOpenChange,
  onAdded,
}: {
  wsId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onAdded?: (member: MemberWithUser) => void;
}) {
  const { t } = useT("settings");
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [adding, setAdding] = useState(false);

  const submit = async () => {
    const trimmed = name.trim();
    if (!trimmed || adding) return;
    setAdding(true);
    try {
      const member = await api.createAssociate(wsId, { name: trimmed });
      toast.success(t(($) => $.members.associate.toast_added, { name: trimmed }));
      setName("");
      onOpenChange(false);
      await qc.invalidateQueries({ queryKey: workspaceKeys.members(wsId) });
      onAdded?.(member);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.members.associate.toast_add_failed));
    } finally {
      setAdding(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.members.associate.add_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.members.associate.add_description)}</DialogDescription>
        </DialogHeader>
        <form
          className="flex flex-col gap-1.5"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <Label htmlFor="associate-name">{t(($) => $.members.associate.name_label)}</Label>
          <Input
            id="associate-name"
            value={name}
            maxLength={80}
            autoFocus
            onChange={(e) => setName(e.target.value)}
            placeholder={t(($) => $.members.associate.name_placeholder)}
          />
        </form>
        <DialogFooter>
          <Button onClick={() => void submit()} disabled={!name.trim() || adding}>
            {adding ? <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" /> : null}
            {adding ? t(($) => $.members.associate.adding) : t(($) => $.members.associate.add_confirm)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
