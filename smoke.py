"""Optional stdio compatibility test against the MCP Python SDK, no phone."""
import asyncio
import os
import tempfile
from pathlib import Path

from mcp import ClientSession, StdioServerParameters
from mcp.client.stdio import stdio_client

async def smoke(profile):
    exe = Path(os.environ.get("LENS_CONNECTOR", Path(__file__).parent / "dist" / "xiaozhuaji-mcp.exe"))
    params = StdioServerParameters(command=str(exe.resolve()),env={"LOCALAPPDATA": profile})
    async with stdio_client(params) as (reader, writer), ClientSession(reader, writer) as client:
        init = await client.initialize()
        assert init.serverInfo.name == "xiaozhuaji-mcp"
        assert init.serverInfo.title == "MewLens MCP"
        await client.send_ping()
        tools = (await client.list_tools()).tools
        assert len(tools) == 9 and all(t.inputSchema["type"] == "object" for t in tools)
        assert (await client.call_tool("take_photo", {"device_id": "phone"})).isError
        print("MCP SDK initialize, ping, nine tools and offline guard OK")

if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="fieldlens-smoke-") as profile:
        asyncio.run(smoke(profile))
