"use client";

import { Badge } from "@multica/ui/components/ui/badge";
import { cn } from "@multica/ui/lib/utils";
import type { MemberKind } from "@multica/core/types";
import { useT } from "../i18n";

/**
 * Whether a member is an associate: an AI assistant that runs outside Multica
 * and signs in with its own member account. Not one of the workspace's agents.
 * A member without a kind (an older server) is human.
 */
export function isAssociateMember(member: { kind?: MemberKind | null } | null | undefined): boolean {
  return member?.kind === "associate";
}

/** Only dedicated accounts can be connected by a workspace manager. */
export function isManagedAssociate(member: { kind?: MemberKind | null; email: string }): boolean {
  return isAssociateMember(member) && member.email.toLowerCase().endsWith("@associate.multica.invalid");
}

/** Neutral label shown beside an associate's name. */
export function AssociateBadge({ className }: { className?: string }) {
  const { t } = useT("members");
  return (
    <Badge variant="outline" className={cn("shrink-0 text-muted-foreground", className)}>
      {t(($) => $.kind.associate)}
    </Badge>
  );
}
