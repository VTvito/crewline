"""
MCP Client - Python wrapper for Model Context Protocol

This client communicates with the Go MCP Server for:
- Tool discovery (GET /list_tools)
- Tool execution (POST /execute_tool)
- Context management (GET /context)
"""

import requests
import json
import logging
from typing import Dict, List, Any
import uuid
from urllib.parse import urlparse

logger = logging.getLogger(__name__)


class MCPClient:
    """Client for communicating with MCP Server"""

    def __init__(self, mcp_url: str = "http://localhost:8083", timeout: int = 10):
        """
        Initialize MCP Client

        Args:
            mcp_url: Base URL of the MCP server
            timeout: Request timeout in seconds
        """
        self.mcp_url = mcp_url.rstrip("/")
        self.timeout = timeout
        self.session_id = str(uuid.uuid4())  # Generate unique session ID
        self.session = requests.Session()

        # Avoid corporate proxy loops when talking to localhost MCP server
        parsed_url = urlparse(self.mcp_url)
        hostname = parsed_url.hostname or ""
        if hostname in ("localhost", "::1") or hostname.startswith("127."):
            self.session.trust_env = False  # Ignore HTTP(S)_PROXY env vars
            self.session.proxies = {}

    def health_check(self) -> bool:
        """
        Check if MCP server is healthy

        Returns:
            True if server is healthy, False otherwise
        """
        try:
            response = self.session.get(
                f"{self.mcp_url}/health",
                timeout=self.timeout,
                allow_redirects=False,  # Prevent redirect loops
            )
            return response.status_code == 200
        except requests.exceptions.RequestException as e:
            logger.error(f"❌ MCP Server health check failed: {e}")
            return False

    def discover_tools(self) -> List[Dict[str, Any]]:
        """
        Discover available tools from MCP server

        Returns:
            List of tool definitions from MCP server

        Raises:
            Exception if discovery fails
        """
        try:
            response = self.session.get(
                f"{self.mcp_url}/list_tools",
                timeout=self.timeout,
                allow_redirects=False,  # Prevent redirect loops
            )
            response.raise_for_status()
            data = response.json()
            tools = data.get("tools", [])
            logger.info(f"✅ Discovered {len(tools)} tools from MCP server")
            return tools
        except requests.exceptions.RequestException as e:
            logger.error(f"❌ Tool discovery failed: {e}")
            raise Exception(f"Failed to discover tools from MCP server: {e}")

    def execute_tool(
        self, tool_name: str, parameters: Dict[str, Any]
    ) -> Dict[str, Any]:
        """
        Execute a tool on the MCP server

        Args:
            tool_name: Name of the tool to execute
            parameters: Parameters to pass to the tool

        Returns:
            Tool execution result

        Raises:
            Exception if execution fails
        """
        # Ensure session_id is in parameters
        if "session_id" not in parameters:
            parameters["session_id"] = self.session_id

        payload = {"tool": tool_name, "params": parameters}

        try:
            response = self.session.post(
                f"{self.mcp_url}/execute_tool",
                json=payload,
                headers={"Content-Type": "application/json"},
                timeout=self.timeout,
                allow_redirects=False,  # Prevent redirect loops
            )
            response.raise_for_status()

            # Better error handling for non-JSON responses
            try:
                result = response.json()
            except json.JSONDecodeError as json_err:
                logger.error(f"❌ Failed to parse JSON response from MCP Server")
                logger.debug(f"   Status: {response.status_code}")
                logger.debug(
                    f"   Content-Type: {response.headers.get('Content-Type', 'unknown')}"
                )
                logger.debug(f"   Body preview: {response.text[:200]}")
                raise Exception(f"Error parsing response: {json_err}")

            if not result.get("success"):
                error_msg = result.get("error", "Unknown error")
                logger.error(f"❌ Tool execution failed: {error_msg}")
                raise Exception(f"Tool execution failed: {error_msg}")

            logger.info(f"✅ Tool {tool_name} executed successfully")
            return result.get("result", {})

        except requests.exceptions.RequestException as e:
            logger.error(f"❌ Tool execution request failed: {e}")
            raise Exception(f"Failed to execute tool {tool_name}: {e}")

    def get_context(self) -> Dict[str, Any]:
        """
        Get current context from MCP server

        Returns:
            Context information
        """
        try:
            response = self.session.get(
                f"{self.mcp_url}/context",
                timeout=self.timeout,
                allow_redirects=False,  # Prevent redirect loops
            )
            response.raise_for_status()
            return response.json()
        except requests.exceptions.RequestException as e:
            logger.error(f"❌ Failed to get context: {e}")
            return {}

    def get_session_context(self) -> Dict[str, Any]:
        """
        Get current session context

        Returns:
            Session context information
        """
        return self.get_session_context_by_id(self.session_id)

    def get_session_context_by_id(self, session_id: str) -> Dict[str, Any]:
        """
        Get session context by specific session ID

        Args:
            session_id: The session ID to query

        Returns:
            Session context information
        """
        try:
            response = self.session.get(
                f"{self.mcp_url}/context",
                params={"session_id": session_id},
                timeout=self.timeout,
                allow_redirects=False,  # Prevent redirect loops with corporate proxy
            )
            if response.status_code == 404:
                return {"error": "Session not found"}
            response.raise_for_status()
            return response.json()
        except requests.exceptions.RequestException as e:
            logger.error(f"❌ Failed to get context for session {session_id}: {e}")
            return {}

    def convert_to_openai_tools(
        self, mcp_tools: List[Dict[str, Any]]
    ) -> List[Dict[str, Any]]:
        """
        Convert MCP tool definitions to OpenAI function calling format

        Args:
            mcp_tools: List of MCP tool definitions

        Returns:
            List of tools in OpenAI format
        """
        openai_tools = []

        for tool in mcp_tools:
            # Build properties dict from parameters
            properties = {}
            required = []

            for param in tool.get("parameters", []):
                param_name = param.get("name")
                param_type = param.get("type", "string")
                param_required = param.get("required", False)

                # Skip session_id - we'll inject it automatically
                if param_name == "session_id":
                    continue

                # Convert MCP type to OpenAI JSON Schema type
                if param_type == "array":
                    # Forward the element schema when the server declares one
                    # (e.g. array-of-objects); default to array-of-strings.
                    item_schema = param.get("items") or {"type": "string"}
                    properties[param_name] = {
                        "type": "array",
                        "items": item_schema,
                        "description": f"Array of {param_name}",
                    }
                elif param_type == "boolean":
                    properties[param_name] = {
                        "type": "boolean",
                        "description": f"Boolean flag for {param_name}",
                    }
                elif param_type in ("number", "integer"):
                    properties[param_name] = {
                        "type": param_type,
                        "description": f"Numeric value for {param_name}",
                    }
                else:
                    properties[param_name] = {
                        "type": "string",
                        "description": f"Parameter {param_name}",
                    }

                if param_required:
                    required.append(param_name)

            # Build OpenAI tool definition
            openai_tool = {
                "type": "function",
                "function": {
                    "name": tool.get("name"),
                    "description": tool.get("description", ""),
                    "parameters": {
                        "type": "object",
                        "properties": properties,
                        "required": required,
                    },
                },
            }

            openai_tools.append(openai_tool)

        logger.debug(f"✅ Converted {len(openai_tools)} MCP tools to OpenAI format")
        return openai_tools

    @staticmethod
    def mutating_tool_names(mcp_tools: List[Dict[str, Any]]) -> set:
        """Return the names of tools flagged as mutating (create/modify data).

        Used by the chat loop to require human-in-the-loop confirmation before
        these tools run.
        """
        return {t.get("name") for t in mcp_tools if t.get("mutating")}

    def reset_session(self):
        """Generate a new session ID"""
        self.session_id = str(uuid.uuid4())
        logger.info(f"🔄 New session ID: {self.session_id}")
