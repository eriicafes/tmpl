import { Deferred } from "@inertiajs/react"

export default function Home({ greeting, stats }: { greeting: string; stats?: { posts: number } }) {
  return (
    <>
      <h1 className="mb-2 text-2xl font-semibold">{greeting}</h1>
      <Deferred data="stats" fallback={<p className="text-gray-500">Loading stats...</p>}>
        <p className="text-gray-600">There are {stats?.posts} posts.</p>
      </Deferred>
    </>
  )
}
