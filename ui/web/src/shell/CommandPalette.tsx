import { CommandDialog, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@donaldgifford/design-system/components/command";
import { IconExternalLink, IconPackage, IconShieldExclamation } from "@tabler/icons-react";
import { useNavigate } from "@tanstack/react-router";
import { useEffect, useState } from "react";

import { useCapabilities, useMe, useUIConfig } from "../api/queries";
import { GROUP_LABELS, navFor, navGroups } from "./nav";

// useCommandShortcut opens the palette on ⌘K or Ctrl+K.
export function useCommandShortcut(open: () => void): void {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() === "k" && (e.metaKey || e.ctrlKey)) {
        e.preventDefault();
        open();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open]);
}

interface CommandPaletteProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

// lookupTerm is the typed text as an identifier to look up. A package
// is a purl; an advisory is a prefix, a hyphen and the rest (CVE-…,
// GHSA-…, PYSEC-…, GO-…), so a page's name never reads as one.
export function lookupTerm(input: string): { advisory?: string; purl?: string } {
  const term = input.trim();
  if (/^pkg:[a-z0-9.+-]+\/\S+$/i.test(term)) return { purl: term };
  if (/^[a-z][a-z0-9]*-[a-z0-9][\w.:-]*$/i.test(term) && /\d/.test(term)) return { advisory: term };
  return {};
}

// CommandPalette jumps to a page, or opens an external link. With
// findings on it also looks up an advisory by its identifier and a
// package by purl (DESIGN-0013 § Navigation).
export function CommandPalette({ open, onOpenChange }: CommandPaletteProps) {
  const navigate = useNavigate();
  const links = useUIConfig().data?.links ?? [];
  const caps = useCapabilities();
  const operator = useMe().data?.operator === true;
  const [input, setInput] = useState("");
  const lookup = caps.findings ? lookupTerm(input) : {};
  const go = (run: () => void) => {
    onOpenChange(false);
    setInput("");
    run();
  };
  return (
    <CommandDialog open={open} onOpenChange={onOpenChange} title="Go to" description="Jump to a page">
      <CommandInput placeholder="Go to…" value={input} onValueChange={setInput} />
      <CommandList>
        <CommandEmpty>Nothing matches.</CommandEmpty>
        {navGroups(navFor(caps, operator)).map(([group, items]) => (
          <CommandGroup key={group} heading={GROUP_LABELS[group]}>
            {items.map((n) => (
              <CommandItem key={n.to} value={`${n.label} ${n.to}`} onSelect={() => go(() => void navigate({ to: n.to }))}>
                <n.icon aria-hidden="true" />
                {n.label}
              </CommandItem>
            ))}
          </CommandGroup>
        ))}
        {lookup.advisory || lookup.purl ? (
          <CommandGroup forceMount heading="Look up">
            {lookup.advisory ? (
              <CommandItem forceMount value={`advisory ${lookup.advisory}`} onSelect={() => go(() => void navigate({ to: "/advisories/$id", params: { id: lookup.advisory ?? "" } }))}>
                <IconShieldExclamation aria-hidden="true" />
                Advisory <span className="font-mono">{lookup.advisory}</span>
              </CommandItem>
            ) : null}
            {lookup.purl ? (
              <CommandItem forceMount value={`package ${lookup.purl}`} onSelect={() => go(() => void navigate({ to: "/packages/$purl", params: { purl: lookup.purl ?? "" } }))}>
                <IconPackage aria-hidden="true" />
                Package <span className="font-mono">{lookup.purl}</span>
              </CommandItem>
            ) : null}
          </CommandGroup>
        ) : null}
        {links.length > 0 ? (
          <CommandGroup heading="Links">
            {links.map((l) => (
              <CommandItem key={l.url} value={`${l.label} ${l.url}`} onSelect={() => go(() => window.open(l.url, "_blank", "noopener,noreferrer"))}>
                <IconExternalLink aria-hidden="true" />
                {l.label}
              </CommandItem>
            ))}
          </CommandGroup>
        ) : null}
      </CommandList>
    </CommandDialog>
  );
}
