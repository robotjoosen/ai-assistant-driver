import unittest

try:
    from wyoming.asr import Transcript
    from wyoming.audio import AudioStop
    from wyoming.server import AsyncEventHandler, AsyncServer

    from fallback import transcribe_via_wyoming

    HAVE_WYOMING = True
except ImportError:  # the standard library is enough for the other tests; run this one in the venv
    HAVE_WYOMING = False


@unittest.skipUnless(HAVE_WYOMING, "needs the wyoming package (run it in the moonshine virtual environment)")
class FallbackTest(unittest.IsolatedAsyncioTestCase):
    async def serve(self, reply: str):
        received = bytearray()

        class Handler(AsyncEventHandler):
            async def handle_event(self, event):
                if event.type == "audio-chunk":
                    received.extend(event.payload)
                if AudioStop.is_type(event.type):
                    await self.write_event(Transcript(text=reply).event())
                    return False
                return True

        server = AsyncServer.from_uri("tcp://127.0.0.1:0")
        await server.start(Handler)
        self.addAsyncCleanup(server.stop)
        port = server._server.sockets[0].getsockname()[1]
        return f"tcp://127.0.0.1:{port}", received

    async def test_returns_the_other_services_transcript_and_sends_all_audio(self):
        uri, received = await self.serve("  what's the weather like today?  ")
        pcm = b"\x01\x00" * 16000

        self.assertEqual(await transcribe_via_wyoming(uri, pcm), "what's the weather like today?")
        self.assertEqual(len(received), len(pcm))

    async def test_an_unreachable_service_gives_an_empty_transcript(self):
        self.assertEqual(await transcribe_via_wyoming("tcp://127.0.0.1:1", b"\x00\x00" * 1600), "")


if __name__ == "__main__":
    unittest.main()
