import { useForm } from "@inertiajs/react"
import type { SubmitEvent } from "react"

type Post = { id: number; title: string }

export default function Posts({ posts }: { posts: Post[] }) {
  const { data, setData, post, processing, errors, reset } = useForm({ title: "" })

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    post("/posts", { onSuccess: () => reset() })
  }

  return (
    <>
      <h1 className="mb-4 text-2xl font-semibold">Posts</h1>
      <form onSubmit={submit} className="mb-6">
        <div className="flex gap-2">
          <input
            value={data.title}
            onChange={(e) => setData("title", e.target.value)}
            placeholder="Title"
            className="flex-1 rounded border border-gray-300 px-3 py-2 text-sm"
          />
          <button
            type="submit"
            disabled={processing}
            className="rounded bg-gray-900 px-4 py-2 text-sm text-white disabled:opacity-50"
          >
            Publish
          </button>
        </div>
        {errors.title && <p className="mt-1 text-sm text-red-600">{errors.title}</p>}
      </form>
      <ul className="divide-y divide-gray-200 border-y border-gray-200">
        {posts.map((p) => <li key={p.id} className="py-2">{p.title}</li>)}
      </ul>
    </>
  )
}
