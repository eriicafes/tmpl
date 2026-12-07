import { Link, usePage } from "@inertiajs/react"
import type { ReactNode } from "react"

export default function Layout({ children }: { children: ReactNode }) {
  const { props, flash } = usePage<{ appName: string }>()
  const toast = flash?.toast
  return (
    <main className="mx-auto my-8 max-w-2xl px-4 font-sans text-gray-900">
      <nav className="mb-6 flex items-center gap-4 text-sm">
        <strong className="mr-auto text-base">{props.appName}</strong>
        <Link href="/" className="hover:underline">Home</Link>
        <Link href="/posts" prefetch className="hover:underline">Posts</Link>
        <Link href="/about" className="hover:underline">About</Link>
        <Link href="/missing" className="hover:underline">Missing</Link>
      </nav>
      {typeof toast === "string" && (
        <p role="status" className="mb-4 rounded border border-emerald-500 bg-emerald-50 px-3 py-2 text-sm">
          {toast}
        </p>
      )}
      {children}
    </main>
  )
}
