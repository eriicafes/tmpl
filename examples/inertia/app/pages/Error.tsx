export default function Error({ error }: { error: { status: number; message: string } }) {
  return (
    <>
      <h1 className="mb-2 text-2xl font-semibold">{error.status}</h1>
      <p className="text-gray-600">{error.message}</p>
    </>
  )
}
