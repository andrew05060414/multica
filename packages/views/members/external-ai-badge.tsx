"use client";

import { Badge } from "@multica/ui/components/ui/badge";
import { cn } from "@multica/ui/lib/utils";
import type { MemberKind } from "@multica/core/types";
import { useT } from "../i18n";

/**
 * Whether a member is an external AI: an assistant that runs outside Multica
 * and signs in with its own member account. Not one of the workspace's agents.
 * A member without a kind (an older server) is human.
 */
export function isExternalAIMember(member: { kind?: MemberKind | null } | null | undefined): boolean {
  return member?.kind === "external_ai";
}

/** Neutral label shown beside an external AI member's name. */
export function ExternalAIBadge({ className }: { className?: string }) {
  const { t } = useT("members");
  return (
    <Badge variant="outline" className={cn("shrink-0 text-muted-foreground", className)}>
      {t(($) => $.kind.external_ai)}
    </Badge>
  );
}
