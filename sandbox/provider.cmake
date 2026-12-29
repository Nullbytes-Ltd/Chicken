# Run project-specific dependency handling only inside the project sandbox.
include(FetchContent)

function(chicken_fetch name)
  cmake_parse_arguments(dep "SYSTEM;EXCLUDE_FROM_ALL;DOWNLOAD_NO_EXTRACT"
    "URL_HASH;URL_MD5;GIT_REPOSITORY;GIT_TAG;SOURCE_DIR;BINARY_DIR;SOURCE_SUBDIR;URL;DOWNLOAD_EXTRACT_TIMESTAMP;GIT_SHALLOW;GIT_PROGRESS"
    "PATCH_COMMAND;FIND_PACKAGE_ARGS;GIT_SUBMODULES" ${ARGN})
  if(dep_DOWNLOAD_NO_EXTRACT OR dep_GIT_SUBMODULES)
    message(FATAL_ERROR "Unsupported FetchContent archive options for ${name}")
  endif()
  if(dep_GIT_REPOSITORY)
    if(NOT dep_GIT_TAG)
      message(FATAL_ERROR "Specify GIT_TAG for ${name}")
    endif()
    set(dep_URL "${dep_GIT_REPOSITORY}")
  elseif(NOT dep_URL MATCHES "^https://")
    return() # Local source directory or local archive.
  endif()

  string(SHA256 key "${dep_URL}|${dep_GIT_TAG}")
  set(archive "/build/${key}.tar.gz")
  execute_process(COMMAND /usr/local/bin/launcher --download
    "${dep_URL}" "${archive}" "${dep_GIT_TAG}" COMMAND_ERROR_IS_FATAL ANY)
  set(options "")
  foreach(arg IN ITEMS URL_HASH URL_MD5 SOURCE_DIR BINARY_DIR DOWNLOAD_EXTRACT_TIMESTAMP PATCH_COMMAND)
    if(DEFINED dep_${arg})
      list(APPEND options ${arg} ${dep_${arg}})
    endif()
  endforeach()
  # CMake checks the declared hash on both cold and cached builds.
  FetchContent_Populate(${name} URL "${archive}" ${options})
  string(TOLOWER "${name}" lower)
  set(src "${${lower}_SOURCE_DIR}")
  set(bin "${${lower}_BINARY_DIR}")
  FetchContent_SetPopulated(${name} SOURCE_DIR "${src}" BINARY_DIR "${bin}")
  if(dep_SOURCE_SUBDIR)
    string(APPEND src "/${dep_SOURCE_SUBDIR}")
  endif()
  if(EXISTS "${src}/CMakeLists.txt")
    set(flags "")
    foreach(flag IN ITEMS EXCLUDE_FROM_ALL SYSTEM)
      if(dep_${flag})
        list(APPEND flags ${flag})
      endif()
    endforeach()
    add_subdirectory("${src}" "${bin}" ${flags})
  endif()
endfunction()

macro(chicken_provide method name)
  chicken_fetch("${name}" ${ARGN})
endmacro()
cmake_language(SET_DEPENDENCY_PROVIDER chicken_provide
  SUPPORTED_METHODS FETCHCONTENT_MAKEAVAILABLE_SERIAL)
